/*
 * Copyright 2026 InfAI (CC SES)
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package report_engine

import (
	"errors"
	"slices"
	"testing"

	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/config"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// reportClient is a client whose permissions stub the test can set up and read back.
func reportClient(t *testing.T) (*Client, *permissionsStub) {
	t.Helper()
	permissions := newPermissionsStub()
	return testClientWithPermissions(t, &fakeDriver{}, permissions), permissions
}

// templateReportClient runs reports through a driver that knows own templates, with
// the template folder configured, so a run is checked against the template permissions.
func templateReportClient(t *testing.T, driver ReportingDriver) (*Client, *permissionsStub) {
	t.Helper()
	permissions := newPermissionsStub()
	client := testClientWithPermissions(t, driver, permissions)
	client.Config.Templates = config.TemplateConfig{Folder: "custom_reports", AuthorRole: "r"}
	return client, permissions
}

func TestSaveReportModelMakesTheCallerTheOwner(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)

	saved, err := client.SaveReportModel(lib.Report{Name: "Monatsbericht"}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}

	if saved.UserId != "owner" || !saved.MayAdministrate {
		t.Errorf("saved = %+v, want the caller as owner and administrable", saved)
	}
	entry, ok := permissions.resources[ReportsTopic][saved.Id]
	if !ok {
		t.Fatalf("no permissions written, have %v", permissions.resources)
	}
	want := permV2.PermissionsMap{Read: true, Write: true, Execute: true, Administrate: true}
	if entry.UserPermissions["owner"] != want {
		t.Errorf("permissions = %+v, want %+v", entry.UserPermissions, want)
	}
}

// A report whose permissions cannot be written would be readable by nobody, so it is
// not stored at all.
func TestSaveReportModelStoresNothingWhenThePermissionsFail(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	permissions.setErr = errors.New("permissions-v2 is down")

	_, err := client.SaveReportModel(lib.Report{Name: "Monatsbericht"}, testToken(t, "owner"))

	if err == nil {
		t.Fatal("expected an error")
	}
	ctx, cancel := dbCtx()
	defer cancel()
	count, countErr := Reports().CountDocuments(ctx, bson.M{})
	if countErr != nil {
		t.Fatal(countErr)
	}
	if count != 0 {
		t.Errorf("%d reports stored, want none", count)
	}
}

// The listing no longer asks mongo who owns a report, so a report shared with the
// caller has to show up and one that is not must not.
func TestGetReportModelsListsWhatTheCallerMayRead(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	mine, err := client.SaveReportModel(lib.Report{Name: "meiner"}, testToken(t, "u1"))
	if err != nil {
		t.Fatal(err)
	}
	shared, err := client.SaveReportModel(lib.Report{Name: "geteilt"}, testToken(t, "u2"))
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := client.SaveReportModel(lib.Report{Name: "fremd"}, testToken(t, "u2"))
	if err != nil {
		t.Fatal(err)
	}
	permissions.share(ReportsTopic, shared.Id, "u1", permV2.PermissionsMap{Read: true})

	reports, err := client.GetReportModels(testToken(t, "u1"), map[string][]string{}, false)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]lib.Report{}
	for _, report := range reports {
		got[report.Id] = report
	}
	if _, listed := got[foreign.Id]; listed {
		t.Error("a report of another user is listed")
	}
	if len(got) != 2 {
		t.Fatalf("got %d reports, want 2: %v", len(got), got)
	}
	if !got[mine.Id].MayAdministrate {
		t.Error("the own report is not administrable")
	}
	if got[shared.Id].MayAdministrate {
		t.Error("a report shared for reading must not be administrable")
	}
	if got[shared.Id].UserId != "u2" {
		t.Errorf("owner of the shared report = %q, want u2", got[shared.Id].UserId)
	}
}

// Without the permissions nothing is known about who may see what, so the listing
// fails instead of answering with every report or with none. The accessible ids and
// the check of several ids are two separate requests of permissions-v2, so each of
// them has to remove the whole answer on its own.
func TestGetReportModelsFailsWhenThePermissionsCannotBeRead(t *testing.T) {
	cases := map[string]func(permissions *permissionsStub){
		"permissions unreachable": func(permissions *permissionsStub) {
			permissions.failErr = errors.New("permissions-v2 is down")
			permissions.failCode = 503
		},
		"only the accessible ids cannot be read": func(permissions *permissionsStub) {
			permissions.listErr = errors.New("permissions-v2 did not answer which ids are accessible")
		},
		"only the administrate check fails": func(permissions *permissionsStub) {
			permissions.multiCheckErr = errors.New("permissions-v2 did not answer the check")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			requireMongo(t)
			client, permissions := reportClient(t)
			if _, err := client.SaveReportModel(lib.Report{Name: "meiner"}, testToken(t, "u1")); err != nil {
				t.Fatal(err)
			}
			setup(permissions)

			reports, err := client.GetReportModels(testToken(t, "u1"), map[string][]string{}, false)

			if err == nil {
				t.Fatalf("got %d reports and no error, want a refusal", len(reports))
			}
			if reports != nil {
				t.Errorf("reports = %v, want none", reports)
			}
		})
	}
}

func TestGetReportModelRefusesAReportTheCallerMayNotRead(t *testing.T) {
	requireMongo(t)
	client, _ := reportClient(t)
	foreign, err := client.SaveReportModel(lib.Report{Name: "fremd"}, testToken(t, "u2"))
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.GetReportModel(foreign.Id, testToken(t, "u1"))

	if !errors.Is(err, lib.ErrAccessDenied) {
		t.Fatalf("err = %v, want access denied", err)
	}
}

// The scheduled runs exchange a token for the owner, so an editor who saves a shared
// report must not become its owner and move the schedule to their own rights.
func TestUpdateReportModelKeepsTheOwner(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	report, err := client.SaveReportModel(lib.Report{Name: "geteilt"}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	permissions.share(ReportsTopic, report.Id, "editor", permV2.PermissionsMap{Read: true, Write: true})

	report.Name = "geaendert"
	report.UserId = "editor"
	if err = client.UpdateReportModel(report, testToken(t, "editor")); err != nil {
		t.Fatal(err)
	}

	stored, err := readReport(report.Id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.UserId != "owner" {
		t.Errorf("owner = %q, want owner", stored.UserId)
	}
	if stored.Name != "geaendert" {
		t.Errorf("name = %q, want the change to have landed", stored.Name)
	}
}

func TestUpdateAndDeleteReportNeedTheirPermission(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	report, err := client.SaveReportModel(lib.Report{Name: "geteilt"}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	// a reader may see the report, an editor may change it but not remove it
	permissions.share(ReportsTopic, report.Id, "reader", permV2.PermissionsMap{Read: true})
	permissions.share(ReportsTopic, report.Id, "editor", permV2.PermissionsMap{Read: true, Write: true})

	updateErr := client.UpdateReportModel(report, testToken(t, "reader"))
	deleteErr := client.DeleteReport(report.Id, testToken(t, "editor"), false)

	for _, err := range []error{updateErr, deleteErr} {
		if !errors.Is(err, lib.ErrAccessDenied) {
			t.Errorf("err = %v, want access denied", err)
		}
	}
	if _, err = readReport(report.Id); err != nil {
		t.Errorf("the report was changed or removed: %v", err)
	}
}

// Updating used to upsert, which would have let a caller create a report under an id
// of their choosing and so without a permission entry.
func TestUpdateReportModelDoesNotCreateAReport(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	permissions.own(ReportsTopic, "ghost", "u1")

	err := client.UpdateReportModel(lib.Report{Id: "ghost", Name: "neu"}, testToken(t, "u1"))

	if !errors.Is(err, mongo.ErrNoDocuments) {
		t.Fatalf("err = %v, want no documents", err)
	}
	if _, err = readReport("ghost"); !errors.Is(err, mongo.ErrNoDocuments) {
		t.Errorf("err = %v, want the report to be absent", err)
	}
}

func TestDeleteReportRemovesTheReportAndItsPermissions(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	report, err := client.SaveReportModel(lib.Report{Name: "weg"}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}

	if err = client.DeleteReport(report.Id, testToken(t, "owner"), false); err != nil {
		t.Fatal(err)
	}

	if _, err = readReport(report.Id); !errors.Is(err, mongo.ErrNoDocuments) {
		t.Errorf("err = %v, want the report to be gone", err)
	}
	if !slices.Contains(permissions.removed, ReportsTopic+"/"+report.Id) {
		t.Errorf("removed = %v, want the permissions of the deleted report gone", permissions.removed)
	}
}

// Reports from before permissions-v2 carry no entry. The backfill gives them one and
// must leave the entries that already exist untouched.
func TestBackfillWritesOnlyForReportsWithoutAnEntry(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	kept, err := client.SaveReportModel(lib.Report{Name: "neu"}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	// shared by hand, which the backfill would overwrite if it did not skip the report
	permissions.share(ReportsTopic, kept.Id, "reader", permV2.PermissionsMap{Read: true})
	insertLegacyReport(t, "old-1", "old-owner")

	if err = client.BackfillReportPermissions(); err != nil {
		t.Fatal(err)
	}

	entry, ok := permissions.resources[ReportsTopic]["old-1"]
	if !ok {
		t.Fatalf("no entry for the old report, have %v", permissions.resources[ReportsTopic])
	}
	if !entry.UserPermissions["old-owner"].Administrate {
		t.Errorf("entry = %+v, want its owner as administrator", entry)
	}
	if !permissions.resources[ReportsTopic][kept.Id].UserPermissions["reader"].Read {
		t.Error("the backfill overwrote an entry that was already there")
	}
}

func TestBackfillIsIdempotent(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	insertLegacyReport(t, "old-1", "old-owner")

	if err := client.BackfillReportPermissions(); err != nil {
		t.Fatal(err)
	}
	permissions.share(ReportsTopic, "old-1", "reader", permV2.PermissionsMap{Read: true})
	if err := client.BackfillReportPermissions(); err != nil {
		t.Fatal(err)
	}

	if !permissions.resources[ReportsTopic]["old-1"].UserPermissions["reader"].Read {
		t.Error("the second run overwrote the entry of the first")
	}
}

// The listing at the start of the backfill is one snapshot. An entry written while the
// backfill runs, which is what sharing a report looks like, must not be overwritten
// with the bare owner rights afterwards.
func TestBackfillSkipsAnEntryThatAppearsWhileItRuns(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	insertLegacyReport(t, "old-1", "old-owner")
	insertLegacyReport(t, "old-2", "old-owner")
	// shared after the listing, so only the single lookup sees it
	permissions.appearing = map[string]bool{"old-2": true}

	if err := client.BackfillReportPermissions(); err != nil {
		t.Fatal(err)
	}

	if _, ok := permissions.resources[ReportsTopic]["old-1"]; !ok {
		t.Errorf("the report without an entry got none, have %v", permissions.resources[ReportsTopic])
	}
	if _, ok := permissions.resources[ReportsTopic]["old-2"]; ok {
		t.Error("the entry that appeared during the run was overwritten")
	}
}

// An entry that cannot be read may exist, so it is not written over. That counts like
// a failed write for this report and leaves the others alone.
func TestBackfillCarriesOnPastAnUnreadableEntry(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	insertLegacyReport(t, "old-1", "old-owner")
	permissions.getErr = errors.New("permissions-v2 did not answer")
	permissions.getCode = 503

	err := client.BackfillReportPermissions()

	if err == nil {
		t.Fatal("expected the failure to be reported")
	}
	if _, ok := permissions.resources[ReportsTopic]["old-1"]; ok {
		t.Error("an entry was written although it could not be read first")
	}
}

// One report that cannot be given an entry must not stop the others, because the
// backfill runs at the start of the service.
func TestBackfillCarriesOnPastAReportWithoutAnOwner(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	insertLegacyReport(t, "old-1", "")
	insertLegacyReport(t, "old-2", "old-owner")

	err := client.BackfillReportPermissions()

	if err == nil {
		t.Fatal("expected the failure to be reported")
	}
	if _, ok := permissions.resources[ReportsTopic]["old-2"]; !ok {
		t.Errorf("the other report got no entry, have %v", permissions.resources[ReportsTopic])
	}
}

// insertLegacyReport stores a report the way a version before permissions-v2 did,
// without writing a permission entry for it.
func insertLegacyReport(t *testing.T, id string, userId string) {
	t.Helper()
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := Reports().InsertOne(ctx, lib.Report{Id: id, UserId: userId, Name: "alt"}); err != nil {
		t.Fatal(err)
	}
}

// A scheduled run renders under the owner's token and mails the result, so an editor
// decides through the queries of a scheduled report what is read under a foreign
// identity. A report with a cron is therefore closed to an editor completely, and
// setting a cron or changing the receivers is closed on every report.
func TestUpdateReportModelRefusesAnEditorAroundTheSchedule(t *testing.T) {
	cases := map[string]struct {
		stored  lib.Report
		change  func(report *lib.Report)
		refused bool
	}{
		"the name of a scheduled report": {
			stored:  lib.Report{Name: "geteilt", Cron: "0 6 1 * *"},
			change:  func(report *lib.Report) { report.Name = "geaendert" },
			refused: true,
		},
		"the queries of a scheduled report": {
			stored: lib.Report{Name: "geteilt", Cron: "0 6 1 * *"},
			change: func(report *lib.Report) {
				report.Data = map[string]lib.ReportObject{"x": {Value: "fremd"}}
			},
			refused: true,
		},
		"setting a cron": {
			stored:  lib.Report{Name: "geteilt"},
			change:  func(report *lib.Report) { report.Cron = "*/5 * * * *" },
			refused: true,
		},
		"other receivers": {
			stored:  lib.Report{Name: "geteilt", EmailReceivers: []string{"owner@example.org"}},
			change:  func(report *lib.Report) { report.EmailReceivers = []string{"fremd@example.org"} },
			refused: true,
		},
		"the first receiver": {
			stored:  lib.Report{Name: "geteilt"},
			change:  func(report *lib.Report) { report.EmailReceivers = []string{"fremd@example.org"} },
			refused: true,
		},
		"the name of a report without a schedule": {
			stored: lib.Report{Name: "geteilt"},
			change: func(report *lib.Report) { report.Name = "geaendert" },
		},
		"the queries of a report without a schedule": {
			stored: lib.Report{Name: "geteilt"},
			change: func(report *lib.Report) {
				report.Data = map[string]lib.ReportObject{"x": {Value: "eigen"}}
			},
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			requireMongo(t)
			client, permissions := reportClient(t)
			report, err := client.SaveReportModel(testCase.stored, testToken(t, "owner"))
			if err != nil {
				t.Fatal(err)
			}
			permissions.share(ReportsTopic, report.Id, "editor", permV2.PermissionsMap{Read: true, Write: true})

			changed := report
			testCase.change(&changed)
			err = client.UpdateReportModel(changed, testToken(t, "editor"))

			if testCase.refused {
				if !errors.Is(err, lib.ErrAccessDenied) {
					t.Fatalf("err = %v, want access denied", err)
				}
				stored, readErr := readReport(report.Id)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if stored.Name != testCase.stored.Name || stored.Cron != testCase.stored.Cron ||
					!slices.Equal(stored.EmailReceivers, testCase.stored.EmailReceivers) || len(stored.Data) != 0 {
					t.Errorf("stored = %+v, want it unchanged", stored)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want the change to land", err)
			}
		})
	}
}

// An administrator may do all of it, the schedule of a scheduled report included.
func TestUpdateReportModelLetsAnAdministratorChangeAScheduledReport(t *testing.T) {
	requireMongo(t)
	client, permissions := reportClient(t)
	report, err := client.SaveReportModel(lib.Report{
		Name:           "geteilt",
		Cron:           "0 6 1 * *",
		EmailReceivers: []string{"owner@example.org"},
	}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	// shared with everything, which is what sharing for administration means
	permissions.share(ReportsTopic, report.Id, "admin", permV2.PermissionsMap{Read: true, Write: true, Execute: true, Administrate: true})

	changed := report
	changed.Name = "geaendert"
	changed.Cron = "*/5 * * * *"
	changed.EmailReceivers = []string{"weiterer@example.org"}
	if err = client.UpdateReportModel(changed, testToken(t, "admin")); err != nil {
		t.Fatal(err)
	}

	stored, err := readReport(report.Id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "geaendert" || stored.Cron != "*/5 * * * *" || !slices.Equal(stored.EmailReceivers, []string{"weiterer@example.org"}) {
		t.Errorf("stored = %+v, want every change to have landed", stored)
	}
	if stored.UserId != "owner" {
		t.Errorf("owner = %q, want it unchanged", stored.UserId)
	}
}

// A run writes the request back into the report, queries and all, so an editor could
// plant the queries of the next scheduled run through a run of their own. The refusal
// comes before the render, not after it.
func TestRunOfAScheduledReportIsRefusedForAnEditorBeforeRendering(t *testing.T) {
	requireMongo(t)
	driver := &fakeDriver{}
	client, permissions := reportClient(t)
	client.Driver = driver
	report, err := client.SaveReportModel(lib.Report{Name: "geplant", Cron: "0 6 1 * *"}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	permissions.share(ReportsTopic, report.Id, "editor", permV2.PermissionsMap{Read: true, Write: true})

	changed := report
	changed.Data = map[string]lib.ReportObject{"x": {Value: "fremd"}}
	_, _, err = client.EnqueueReportFileCreation(changed, testToken(t, "editor"))

	if !errors.Is(err, lib.ErrAccessDenied) {
		t.Fatalf("err = %v, want access denied", err)
	}
	if rendered := driver.renders(); len(rendered) != 0 {
		t.Errorf("rendered %v, want nothing rendered", rendered)
	}
	stored, err := readReport(report.Id)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Data) != 0 {
		t.Errorf("data = %v, want the stored queries untouched", stored.Data)
	}
}

func TestUpdateReportModelLetsAnAdministratorSetTheScheduleAndTheReceivers(t *testing.T) {
	requireMongo(t)
	client, _ := reportClient(t)
	report, err := client.SaveReportModel(lib.Report{Name: "meiner"}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}

	report.Cron = "*/5 * * * *"
	report.EmailReceivers = []string{"owner@example.org"}
	if err = client.UpdateReportModel(report, testToken(t, "owner")); err != nil {
		t.Fatal(err)
	}

	stored, err := readReport(report.Id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Cron != "*/5 * * * *" || !slices.Equal(stored.EmailReceivers, []string{"owner@example.org"}) {
		t.Errorf("stored = %+v, want the schedule and the receivers changed", stored)
	}
	if stored.ScheduledFor == nil {
		t.Error("no next run was calculated for the new schedule")
	}
}

// The permission is held on the report, while the engine hands out any file by its id
// alone. Without the check the right to read one report would reach the files of every
// other, so a file the report does not carry is answered like one that does not exist.
func TestReportFileOfAnotherReportIsRefused(t *testing.T) {
	requireMongo(t)
	driver := &fakeDriver{}
	client, _ := reportClient(t)
	client.Driver = driver
	report, err := client.SaveReportModel(lib.Report{
		Name:        "meiner",
		ReportFiles: []lib.ReportFile{{Id: "file-1"}},
	}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, downloadErr := client.DownloadReportFile(report.Id, "file-of-another-report", testToken(t, "owner"))
	deleteErr := client.DeleteCreatedReportFile(report.Id, "file-of-another-report", testToken(t, "owner"))

	for _, err := range []error{downloadErr, deleteErr} {
		// its own error, so the answer can name a file and not a template
		if !errors.Is(err, lib.ErrReportFileNotFound) {
			t.Errorf("err = %v, want the report file refusal", err)
		}
	}
	if len(driver.deleted) != 0 {
		t.Errorf("deleted = %v, want the engine untouched", driver.deleted)
	}
}

func TestReportFileOfTheReportItselfIsAnswered(t *testing.T) {
	requireMongo(t)
	driver := &fakeDriver{}
	client, _ := reportClient(t)
	client.Driver = driver
	report, err := client.SaveReportModel(lib.Report{
		Name:        "meiner",
		ReportFiles: []lib.ReportFile{{Id: "file-1"}},
	}, testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}

	content, _, _, err := client.DownloadReportFile(report.Id, "file-1", testToken(t, "owner"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "content of file-1" {
		t.Errorf("content = %q, want the file of the report", content)
	}
	if err = client.DeleteCreatedReportFile(report.Id, "file-1", testToken(t, "owner")); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(driver.deleted, "file-1") {
		t.Errorf("deleted = %v, want the file removed in the engine", driver.deleted)
	}
	stored, err := readReport(report.Id)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.ReportFiles) != 0 {
		t.Errorf("files = %v, want the file gone from the report", stored.ReportFiles)
	}
}

// The admin listing skips every check, so it may administrate each report it answers.
// Saying otherwise would make a user interface hide deleting and sharing.
func TestAdminListingMarksEveryReportAdministrable(t *testing.T) {
	requireMongo(t)
	client, _ := reportClient(t)
	if _, err := client.SaveReportModel(lib.Report{Name: "einer"}, testToken(t, "u1")); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SaveReportModel(lib.Report{Name: "anderer"}, testToken(t, "u2")); err != nil {
		t.Fatal(err)
	}

	reports, err := client.GetReportModels(testToken(t, "admin"), map[string][]string{}, true)
	if err != nil {
		t.Fatal(err)
	}

	if len(reports) != 2 {
		t.Fatalf("got %d reports, want both", len(reports))
	}
	for _, report := range reports {
		if !report.MayAdministrate {
			t.Errorf("report %q = %+v, want it administrable", report.Id, report)
		}
	}
}

// The engine resolves the template of a run by its name, so the check in the run is
// the only thing that keeps a report from rendering another author's template.
func TestCreateReportFileRefusesAnotherAuthorsTemplate(t *testing.T) {
	requireMongo(t)
	driver := &templateDriverStub{templates: listedTemplates(), folders: []string{"custom-folder", "group-folder"}}
	client, permissions := templateReportClient(t, driver)
	permissions.own(TemplatesTopic, "foreign", "someone-else")

	_, _, err := client.CreateReportFile(lib.Report{Name: "Bericht", TemplateName: "Fremde"}, testToken(t, "u1"))

	if !errors.Is(err, lib.ErrAccessDenied) {
		t.Fatalf("err = %v, want access denied", err)
	}
	if rendered := driver.renders(); len(rendered) != 0 {
		t.Errorf("rendered %v, want nothing rendered", rendered)
	}
}

func TestCreateReportFileRunsAStandardTemplateForEveryone(t *testing.T) {
	requireMongo(t)
	driver := &templateDriverStub{templates: listedTemplates(), folders: []string{"custom-folder", "group-folder"}}
	client, _ := templateReportClient(t, driver)

	_, fileId, err := client.CreateReportFile(lib.Report{Name: "Bericht", TemplateName: "Standard"}, testToken(t, "u1"))
	if err != nil {
		t.Fatal(err)
	}

	if fileId == "" || len(driver.renders()) != 1 {
		t.Errorf("file %q, rendered %v, want one report file", fileId, driver.renders())
	}
}

// A template from a subfolder has no entry in permissions-v2 and never will: the run
// must not be refused for the lack of one, or every report built on such a template
// would stop rendering.
func TestCreateReportFileRunsATemplateFromASubfolder(t *testing.T) {
	requireMongo(t)
	driver := &templateDriverStub{templates: listedTemplates(), folders: []string{"custom-folder", "group-folder"}}
	client, _ := templateReportClient(t, driver)

	_, fileId, err := client.CreateReportFile(lib.Report{Name: "Bericht", TemplateName: "Aeltere"}, testToken(t, "u1"))
	if err != nil {
		t.Fatal(err)
	}

	if fileId == "" || len(driver.renders()) != 1 {
		t.Errorf("file %q, rendered %v, want one report file", fileId, driver.renders())
	}
}
