# A report belongs to its creator

Who may see a report, who may change it, and which run sends it by mail. All
three follow from the code rather than from configuration, and all three decide
what a user needs access to.

## Applies when

Changing ownership, the listing filters, the sharing of a report or a template,
or the mail path — or answering whether a user can be taken off the reporting
endpoints and still receive their report.

**Not this if**: the question is how a job is stored, scheduled or recovered.
That is [report job design](report-job-design.md).

## Ownership is fixed at creation, access is not

`SaveReportModel` sets `UserId` from the token of the caller and writes the
permissions-v2 entry of the report before it stores the document, so a report
can never exist without an owner. `UpdateReportModel` takes `UserId` from the
stored document and not from the caller: whoever a report is shared with may
change it, but the owner stays the creator. That matters because a scheduled run
exchanges a token for `job.UserId`, so taking the ownership over would move the
schedule to a different account.

Every read and write path asks permissions-v2 under the topic `reports` instead
of filtering on `userid`:

- `GetReportModel` and `DownloadReportFile` need `read`,
- `UpdateReportModel`, `DeleteCreatedReportFile` and a run that appends a file
  to an existing report need `write`, and `administrate` as soon as the stored
  report carries a `Cron`: a scheduled run renders under the owner's token and
  mails the result, so an editor must not be able to steer it. Setting a `Cron`
  or changing `EmailReceivers` needs `administrate` in every case,
- `DeleteReport` needs `administrate`, which is what the creator and anyone the
  report was shared with as an administrator holds.

`GetReportModels` lists the ids permissions-v2 reports as readable and queries
MongoDB for those. A failed lookup fails the whole listing: an empty list would
be indistinguishable from a user who owns nothing.

A file is reached through its report, so `DownloadReportFile` and
`DeleteCreatedReportFile` also check that the id belongs to the report they just
authorised. The engine knows nothing of reports and hands out any file by its id.

`DeleteReport` keeps its admin flag, which skips the check the way it used to
skip the owner filter.

## Where a template lies decides who separates it

Three places, three regimes, and `placementIn` tells them apart:

- **In `TEMPLATE_FOLDER` itself.** Written through this service, so the topic
  `report-templates` decides. All of them share one jsreport folder that every
  author may read and write, so jsreport separates nothing here.
- **In a subfolder of it.** A template from the group folder model. It carries
  no owner this service could have guessed, so it keeps the only separation it
  ever had: the jsreport folder rights of its group. permissions-v2 is not asked
  about it, and an entry that appeared later would be ignored.
- **Outside.** Every template the sync installs. Readable for everyone, and
  `UpdateTemplate` and `DeleteTemplate` refuse it outright.

Rendering resolves a template by its **name**, not by the id the report carries,
so `assertReportTemplateReadable` checks every template of that name **in the
folder itself**. A report that names a template it may not read fails instead of
rendering it.

## Only a scheduled run sends mail

`enqueueDueReports` inserts the job with `SendEmail: true`, while
`EnqueueReportFileCreation`, the path behind `POST /report/create`, leaves the
field at its zero value. A run triggered from the frontend produces a file to
download and sends nothing, however many addresses the report carries in
`EmailReceivers`. There is no "send now".

The mail itself goes out as BCC to those addresses, from the configured sender,
with the file attached. `AttachmentName` builds that attachment's name from the
report's own name and the day of the run, in `lib.DefaultTimeZone` rather than
the server's zone, so a run shortly after midnight is not dated to the day
before. Up to v1.13.0 the name was the render engine's file id, which told the
recipient nothing and sorted by chance in a folder.

## A scheduled run acts as the owner

The worker exchanges a fresh token for `job.UserId` at Keycloak, so a run reads
the platform with the rights of the report's owner, not of a service account —
and over the configured platform url, which in a deployment is the public
gateway. Whatever authorizes requests there applies to that user: a report fails
to render once its owner loses one of the rights the data collection needs
(`/device-manager/devices`, the timescale queries, the connection log).

The mail path does not go that way. `DownloadReportFile` reads the report from
MongoDB and the file from the render driver, both directly, so revoking a user's
access to this service's own endpoints does not stop their mail.

## Reports from before permissions-v2

`BackfillReportPermissions` runs at every start and writes an owner entry for
every stored report that has none. It reads the entry of each report once more
immediately before writing it, so a share made while the backfill runs is not
overwritten. A report whose `userid` is empty gets no entry, because
permissions-v2 refuses a resource without a user who may administrate it. Such a
report is logged with its id and is then readable for nobody.

Templates need no backfill. An old one stays in its subfolder under the regime
it was created in.
