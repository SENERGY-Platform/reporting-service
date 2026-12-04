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
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/config"
)

// templateDriverStub is a driver that can write templates and records what it was given.
type templateDriverStub struct {
	fakeDriver
	source   lib.TemplateSource
	rendered []lib.PreviewRender
	data     map[string]interface{}

	// folders is the template folder and what lies below it.
	folders   []string
	folderErr error
	// templates is what GetTemplates answers.
	templates []lib.Template
	// byId is the folder of a template, which tells an own template from a standard one.
	byId map[string]string

	lookedUp  string
	createdIn string
	created   lib.Template
	createErr error
	updated   []string
	deleted   []string
	deleteErr error
}

func (d *templateDriverStub) FindFolderShortId(name string, _ string) (string, error) {
	d.lookedUp = name
	if d.folderErr != nil {
		return "", d.folderErr
	}
	return "custom-folder", nil
}

func (d *templateDriverStub) FindTemplateFolderShortIds(name string, _ string) (string, []string, error) {
	d.lookedUp = name
	if d.folderErr != nil {
		return "", nil, d.folderErr
	}
	folders := d.folders
	if folders == nil {
		folders = []string{"custom-folder"}
	}
	return folders[0], folders, nil
}

func (d *templateDriverStub) TemplateFolderShortId(id string, _ string) (string, error) {
	folder, ok := d.byId[id]
	if !ok {
		return "", lib.ErrNotFound
	}
	return folder, nil
}

func (d *templateDriverStub) TemplateIdsByName(name string, folderShortIds []string, _ string) ([]string, error) {
	var ids []string
	for _, template := range d.templates {
		if template.Name == name && slices.Contains(folderShortIds, template.FolderShortId) {
			ids = append(ids, template.Id)
		}
	}
	return ids, nil
}

func (d *templateDriverStub) GetTemplates(string) ([]lib.Template, error) {
	return append([]lib.Template(nil), d.templates...), nil
}

func (d *templateDriverStub) GetTemplateById(id string, _ string) (lib.Template, error) {
	for _, template := range d.templates {
		if template.Id == id {
			return template, nil
		}
	}
	return lib.Template{}, lib.ErrNotFound
}

func (d *templateDriverStub) CreateTemplate(folder string, input lib.TemplateInput, _ string) (lib.Template, error) {
	d.createdIn = folder
	if d.createErr != nil {
		return lib.Template{}, d.createErr
	}
	created := d.created
	if created.Id == "" {
		created = lib.Template{Id: "new-template", Name: input.Name}
	}
	return created, nil
}

func (d *templateDriverStub) UpdateTemplate(id string, _ lib.TemplateInput, _ string) (lib.Template, error) {
	d.updated = append(d.updated, id)
	return lib.Template{Id: id}, nil
}

func (d *templateDriverStub) DeleteTemplate(id string, _ string) error {
	d.deleted = append(d.deleted, id)
	return d.deleteErr
}

func (d *templateDriverStub) GetTemplateSource(string, string) (lib.TemplateSource, error) {
	return d.source, nil
}

func (d *templateDriverStub) RenderInline(render lib.PreviewRender, data map[string]interface{}, _ string) ([]byte, string, error) {
	d.rendered = append(d.rendered, render)
	d.data = data
	return []byte("PNG"), "image/png", nil
}

func templatesConfig() *config.Config {
	return &config.Config{Templates: config.TemplateConfig{Folder: "custom_reports", AuthorRole: "r"}}
}

// templateClient has templates configured and a permissions stub to write into.
func templateClient(driver ReportingDriver) (*Client, *permissionsStub) {
	permissions := newPermissionsStub()
	return &Client{Driver: driver, Config: templatesConfig(), Permissions: permissions}, permissions
}

func previewClient(driver ReportingDriver) *Client {
	return &Client{Driver: driver, Config: &config.Config{}, Permissions: newPermissionsStub()}
}

func previewToken() string { return userToken("u1") }

// userToken is an unsigned token for the given subject.
func userToken(userId string) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return "Bearer " + enc(map[string]string{"alg": "none"}) + "." + enc(map[string]any{"sub": userId}) + ".sig"
}

func TestPreviewFillsTheDataLikeARunAndStoresNothing(t *testing.T) {
	driver := &templateDriverStub{}
	client := previewClient(driver)

	content, contentType, err := client.PreviewTemplate(lib.TemplatePreviewRequest{
		Template: &lib.TemplatePreviewDraft{Recipe: "chrome-pdf", Content: "x"},
		Data: map[string]lib.ReportObject{
			"title": {DataType: lib.DataType{Name: "title", ValueType: "string"}, Value: "Hallo"},
		},
	}, false, previewToken())
	if err != nil {
		t.Fatal(err)
	}

	if string(content) != "PNG" || contentType != "image/png" {
		t.Errorf("answer = %q %q", content, contentType)
	}
	if driver.data["title"] != "Hallo" {
		t.Errorf("data = %v, want the report object resolved", driver.data)
	}
	if len(driver.rendered) != 1 || !driver.rendered[0].Image {
		t.Errorf("rendered = %+v, want one image render", driver.rendered)
	}
	if len(driver.renders()) != 0 {
		t.Error("a preview must not create a report file")
	}
}

func TestPreviewResolvesAFiguresQuery(t *testing.T) {
	driver := &templateDriverStub{}
	client := previewClient(driver)

	_, _, err := client.PreviewTemplate(lib.TemplatePreviewRequest{
		Template: &lib.TemplatePreviewDraft{Recipe: "chrome-pdf", Content: "x"},
		Data: map[string]lib.ReportObject{
			"consumption": {DataType: lib.DataType{Name: "consumption", ValueType: "object"}, FiguresQuery: &lib.FiguresQuery{
				GraphId: "g", Period: lib.FiguresPeriod{Kind: "previousMonth"},
			}},
		},
	}, false, previewToken())

	// no figures service is configured, which only a resolved figuresQuery notices
	if !errors.Is(err, ErrPreviewData) {
		t.Fatalf("err = %v, want the preview data error", err)
	}
	if len(driver.rendered) != 0 {
		t.Error("nothing may be rendered without the data")
	}
}

func TestPreviewOfAStoredTemplateRendersItsSourceInTheRequestedForm(t *testing.T) {
	driver := &templateDriverStub{source: lib.TemplateSource{Recipe: "html-to-xlsx", Content: "stored"}}
	client := previewClient(driver)

	_, _, err := client.PreviewTemplate(lib.TemplatePreviewRequest{TemplateId: "t1"}, true, previewToken())
	if err != nil {
		t.Fatal(err)
	}

	if len(driver.rendered) != 1 || driver.rendered[0].Image || driver.rendered[0].Recipe != "html-to-xlsx" || driver.rendered[0].Content != "stored" {
		t.Errorf("rendered = %+v, want the stored source as a file", driver.rendered)
	}
}

func TestDriverWithoutTemplateAuthoringIsReported(t *testing.T) {
	client := previewClient(&fakeDriver{})

	_, err := client.CreateTemplate(lib.TemplateInput{Name: "n"}, previewToken())

	if !errors.Is(err, ErrTemplateAuthoringUnavailable) {
		t.Fatalf("err = %v, want the unavailable error", err)
	}
}

// Own templates lie in the template folder itself, not in a subfolder per group.
func TestCreateTemplateWritesIntoTheTemplateFolderAndMakesTheAuthorTheOwner(t *testing.T) {
	driver := &templateDriverStub{}
	client, permissions := templateClient(driver)

	template, err := client.CreateTemplate(lib.TemplateInput{Name: "n"}, userToken("author"))
	if err != nil {
		t.Fatal(err)
	}

	if driver.lookedUp != "custom_reports" || driver.createdIn != "custom-folder" {
		t.Errorf("looked up %q, created in %q", driver.lookedUp, driver.createdIn)
	}
	if !template.Own || !template.MayAdministrate {
		t.Errorf("template = %+v, want own and administrable", template)
	}
	entry, ok := permissions.resources[TemplatesTopic]["new-template"]
	if !ok {
		t.Fatalf("no permissions written, have %v", permissions.resources)
	}
	want := permV2.PermissionsMap{Read: true, Write: true, Execute: true, Administrate: true}
	if entry.UserPermissions["author"] != want {
		t.Errorf("permissions = %+v, want %+v for the author", entry.UserPermissions, want)
	}
}

// A template whose permissions were not written could be read and deleted by nobody,
// so it must not stay.
func TestCreateTemplateRemovesTheTemplateWhenItsPermissionsCannotBeWritten(t *testing.T) {
	driver := &templateDriverStub{}
	client, permissions := templateClient(driver)
	permissions.setErr = errors.New("permissions-v2 is down")

	_, err := client.CreateTemplate(lib.TemplateInput{Name: "n"}, userToken("author"))

	if err == nil {
		t.Fatal("expected an error")
	}
	if !slices.Contains(driver.deleted, "new-template") {
		t.Errorf("deleted = %v, want the template removed again", driver.deleted)
	}
}

func TestUpdateAndDeleteNeedThePermissionAndNotTheFolder(t *testing.T) {
	driver := &templateDriverStub{byId: map[string]string{"t1": "custom-folder"}}
	client, permissions := templateClient(driver)
	permissions.own(TemplatesTopic, "t1", "author")

	if _, err := client.UpdateTemplate("t1", lib.TemplateInput{Name: "n"}, userToken("author")); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteTemplate("t1", userToken("author")); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(driver.updated, []string{"t1"}) || !slices.Equal(driver.deleted, []string{"t1"}) {
		t.Errorf("updated %v, deleted %v", driver.updated, driver.deleted)
	}
	if !slices.Contains(permissions.removed, TemplatesTopic+"/t1") {
		t.Errorf("removed = %v, want the permissions of the deleted template gone", permissions.removed)
	}
}

func TestUpdateAndDeleteAreRefusedWithoutThePermission(t *testing.T) {
	driver := &templateDriverStub{byId: map[string]string{"t1": "custom-folder"}}
	client, permissions := templateClient(driver)
	permissions.own(TemplatesTopic, "t1", "author")
	// a reader may see the template but not change it
	permissions.share(TemplatesTopic, "t1", "reader", permV2.PermissionsMap{Read: true})

	_, updateErr := client.UpdateTemplate("t1", lib.TemplateInput{Name: "n"}, userToken("reader"))
	deleteErr := client.DeleteTemplate("t1", userToken("reader"))

	for _, err := range []error{updateErr, deleteErr} {
		if !errors.Is(err, lib.ErrAccessDenied) {
			t.Errorf("err = %v, want access denied", err)
		}
	}
	if len(driver.updated) != 0 || len(driver.deleted) != 0 {
		t.Errorf("updated %v, deleted %v, want nothing", driver.updated, driver.deleted)
	}
}

// Deleting needs more than writing: a shared editor must not remove the template.
func TestDeleteIsRefusedForAnEditorWithoutAdministrate(t *testing.T) {
	driver := &templateDriverStub{byId: map[string]string{"t1": "custom-folder"}}
	client, permissions := templateClient(driver)
	permissions.own(TemplatesTopic, "t1", "author")
	permissions.share(TemplatesTopic, "t1", "editor", permV2.PermissionsMap{Read: true, Write: true})

	err := client.DeleteTemplate("t1", userToken("editor"))

	if !errors.Is(err, lib.ErrAccessDenied) {
		t.Fatalf("err = %v, want access denied", err)
	}
}

func listedTemplates() []lib.Template {
	return []lib.Template{
		{Id: "standard", Name: "Standard", FolderShortId: "senergy-reports"},
		{Id: "mine", Name: "Meine", FolderShortId: "custom-folder"},
		{Id: "older", Name: "Aeltere", FolderShortId: "group-folder"},
		{Id: "foreign", Name: "Fremde", FolderShortId: "custom-folder"},
	}
}

// The list carries the standard templates, the templates of the template folder
// itself the caller may read, and every template from a subfolder. For the folder
// itself permissions-v2 decides, including that a template shared for reading is not
// administrable. A template from a subfolder comes from the group model and has no
// entry to ask about: that jsreport answered with it is the group's read right.
func TestTemplateListKeepsTheStandardOnesTheReadableOwnOnesAndTheLegacyOnes(t *testing.T) {
	listed := append(listedTemplates(), lib.Template{Id: "shared", Name: "Geteilte", FolderShortId: "custom-folder"})
	driver := &templateDriverStub{templates: listed, folders: []string{"custom-folder", "group-folder"}}
	client, permissions := templateClient(driver)
	permissions.own(TemplatesTopic, "mine", "u1")
	permissions.own(TemplatesTopic, "foreign", "someone-else")
	permissions.own(TemplatesTopic, "shared", "someone-else")
	// shared for reading only, so it is listed but not administrable
	permissions.share(TemplatesTopic, "shared", "u1", permV2.PermissionsMap{Read: true})
	// "older" lies in a subfolder and deliberately has no entry at all

	templates, err := client.GetTemplates(previewToken())
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]lib.Template{}
	for _, template := range templates {
		got[template.Id] = template
	}
	if _, inList := got["foreign"]; inList {
		t.Error("a template of another author in the template folder is listed")
	}
	if len(got) != 4 {
		t.Fatalf("got %d templates, want 4: %v", len(got), templates)
	}
	if got["standard"].Own || got["standard"].MayAdministrate {
		t.Errorf("standard template = %+v, want neither own nor administrable", got["standard"])
	}
	if !got["mine"].Own || !got["mine"].MayAdministrate {
		t.Errorf("own template = %+v, want own and administrable", got["mine"])
	}
	if !got["shared"].Own || got["shared"].MayAdministrate {
		t.Errorf("shared template = %+v, want own but not administrable", got["shared"])
	}
	if !got["older"].Own || !got["older"].MayAdministrate {
		t.Errorf("template from a subfolder = %+v, want own and administrable", got["older"])
	}
}

// A template from the group folder model carries its owner nowhere: he stood in the
// name of the group folder. permissions-v2 knows nothing about it, and asking it
// would take the template away from everyone. jsreport keeps the groups apart through
// the folder rights, which is the separation such a template was created with and the
// only one it has.
func TestLegacyTemplateFromASubfolderStaysUsableWithoutAnEntry(t *testing.T) {
	driver := &templateDriverStub{
		templates: listedTemplates(),
		folders:   []string{"custom-folder", "group-folder"},
		byId:      map[string]string{"older": "group-folder"},
	}
	client, permissions := templateClient(driver)

	template, err := client.GetTemplateById("older", previewToken())
	if err != nil {
		t.Fatalf("reading it was refused: %v", err)
	}
	if !template.Own || !template.MayAdministrate {
		t.Errorf("template = %+v, want own and administrable", template)
	}
	if err = client.assertTemplateReadable("older", previewToken()); err != nil {
		t.Errorf("a read of it was refused: %v", err)
	}
	if err = client.assertReportTemplateReadable("Aeltere", previewToken()); err != nil {
		t.Errorf("a run on its name was refused: %v", err)
	}
	if _, err = client.UpdateTemplate("older", lib.TemplateInput{Name: "n"}, previewToken()); err != nil {
		t.Errorf("changing it was refused: %v", err)
	}
	if err = client.DeleteTemplate("older", previewToken()); err != nil {
		t.Errorf("deleting it was refused: %v", err)
	}
	if !slices.Equal(driver.updated, []string{"older"}) || !slices.Equal(driver.deleted, []string{"older"}) {
		t.Errorf("updated %v, deleted %v, want both to have reached the engine", driver.updated, driver.deleted)
	}
	if len(permissions.removed) != 0 {
		t.Errorf("removed = %v, want no permission entry touched", permissions.removed)
	}
}

// A standard template is none of this service's business. Until the boundary moved to
// the template folder itself, the missing permission entry refused a change to one,
// and the engine does not refuse it on its own.
func TestUpdateAndDeleteRefuseATemplateOutsideTheTemplateFolder(t *testing.T) {
	driver := &templateDriverStub{
		folders: []string{"custom-folder", "group-folder"},
		byId:    map[string]string{"standard": "senergy-reports"},
	}
	client, _ := templateClient(driver)

	_, updateErr := client.UpdateTemplate("standard", lib.TemplateInput{Name: "n"}, previewToken())
	deleteErr := client.DeleteTemplate("standard", previewToken())

	for _, err := range []error{updateErr, deleteErr} {
		if !errors.Is(err, lib.ErrOutsideTemplateFolder) {
			t.Errorf("err = %v, want the refusal outside the template folder", err)
		}
	}
	if len(driver.updated) != 0 || len(driver.deleted) != 0 {
		t.Errorf("updated %v, deleted %v, want nothing", driver.updated, driver.deleted)
	}
}

// All own templates lie in one folder that every author may read, so a failure to
// read the permissions must not fall back to listing them. The accessible ids and the
// check of several ids are two separate requests of permissions-v2, so each of them
// has to remove the whole answer on its own.
func TestTemplateListFailsRatherThanShowingEverything(t *testing.T) {
	cases := map[string]func(driver *templateDriverStub, permissions *permissionsStub){
		"permissions unreachable": func(_ *templateDriverStub, permissions *permissionsStub) {
			permissions.failErr = errors.New("permissions-v2 is down")
			permissions.failCode = 503
		},
		"only the accessible ids cannot be read": func(_ *templateDriverStub, permissions *permissionsStub) {
			permissions.listErr = errors.New("permissions-v2 did not answer which ids are accessible")
		},
		"only the administrate check fails": func(_ *templateDriverStub, permissions *permissionsStub) {
			permissions.multiCheckErr = errors.New("permissions-v2 did not answer the check")
		},
		"the template folder lookup fails": func(driver *templateDriverStub, _ *permissionsStub) {
			driver.folderErr = errors.New("jsreport is down")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			driver := &templateDriverStub{templates: listedTemplates(), folders: []string{"custom-folder", "group-folder"}}
			client, permissions := templateClient(driver)
			permissions.own(TemplatesTopic, "mine", "u1")
			setup(driver, permissions)

			templates, err := client.GetTemplates(previewToken())

			if err == nil {
				t.Fatalf("got %v templates and no error, want a refusal", len(templates))
			}
			if templates != nil {
				t.Errorf("templates = %v, want none", templates)
			}
		})
	}
}

// Clearing TEMPLATE_AUTHOR_ROLE stops writing templates, which the readme offers as a
// switch. What was written before it stays somebody's, so reading has to stay
// separated: otherwise every account would be handed everyone else's templates.
func TestTemplatesStaySeparatedWithoutAnAuthorRole(t *testing.T) {
	driver := &templateDriverStub{templates: listedTemplates(), folders: []string{"custom-folder", "group-folder"}}
	permissions := newPermissionsStub()
	client := &Client{
		Driver:      driver,
		Config:      &config.Config{Templates: config.TemplateConfig{Folder: "custom_reports"}},
		Permissions: permissions,
	}
	permissions.own(TemplatesTopic, "mine", "u1")
	permissions.own(TemplatesTopic, "foreign", "someone-else")

	templates, err := client.GetTemplates(previewToken())
	if err != nil {
		t.Fatal(err)
	}

	listed := map[string]bool{}
	for _, template := range templates {
		listed[template.Id] = true
	}
	if listed["foreign"] {
		t.Error("a template of another author in the template folder is listed")
	}
	// the subfolder is the group model, where jsreport decides and the author role
	// never had anything to do with it
	if !listed["older"] {
		t.Error("a template from a subfolder is missing from the list")
	}
	if err = client.assertReportTemplateReadable("Fremde", previewToken()); !errors.Is(err, lib.ErrAccessDenied) {
		t.Errorf("err = %v, want a run from another author's template refused", err)
	}
}

// Without the template folder an own template cannot be told from a standard one, and
// a template that passed as a standard one would be readable by everyone. A caller who
// cannot list the folder is therefore refused instead of being handed a list, and the
// same goes for a run, which resolves its template by name in that very folder.
func TestCallerWithoutTheTemplateFolderIsRefused(t *testing.T) {
	driver := &templateDriverStub{templates: listedTemplates(), folderErr: lib.ErrTemplateFolderAccess}
	client, permissions := templateClient(driver)
	permissions.own(TemplatesTopic, "foreign", "someone-else")

	templates, err := client.GetTemplates(previewToken())

	if !errors.Is(err, lib.ErrTemplateFolderAccess) {
		t.Fatalf("err = %v, want the folder refusal", err)
	}
	if templates != nil {
		t.Errorf("templates = %v, want none", templates)
	}
	if err = client.assertReportTemplateReadable("Standard", previewToken()); !errors.Is(err, lib.ErrTemplateFolderAccess) {
		t.Errorf("err = %v, want a run refused while the own templates are unknown", err)
	}
}

// Without a template folder nothing was written through this service, so every
// template is a standard one and the list needs no permission lookup.
func TestTemplateListWithoutTemplateAuthoringMarksNothing(t *testing.T) {
	cases := map[string]*Client{
		"templates not configured":      {Driver: &templateDriverStub{templates: listedTemplates()}, Config: &config.Config{}, Permissions: newPermissionsStub()},
		"driver cannot write templates": {Driver: &listOnlyDriver{templates: listedTemplates()}, Config: templatesConfig(), Permissions: newPermissionsStub()},
	}
	for name, client := range cases {
		t.Run(name, func(t *testing.T) {
			templates, err := client.GetTemplates(previewToken())
			if err != nil {
				t.Fatal(err)
			}
			if len(templates) != 4 {
				t.Fatalf("got %d templates, want 4", len(templates))
			}
			for _, template := range templates {
				if template.Own || template.MayAdministrate {
					t.Errorf("template %q = %+v, want a standard template", template.Id, template)
				}
			}
		})
	}
}

// listOnlyDriver cannot write templates at all, as a driver other than jsreport.
type listOnlyDriver struct {
	fakeDriver
	templates []lib.Template
}

func (d *listOnlyDriver) GetTemplates(string) ([]lib.Template, error) {
	return append([]lib.Template(nil), d.templates...), nil
}

func TestGetTemplateByIdRefusesAnOwnTemplateTheCallerMayNotRead(t *testing.T) {
	driver := &templateDriverStub{templates: listedTemplates(), folders: []string{"custom-folder", "group-folder"}}
	client, permissions := templateClient(driver)
	permissions.own(TemplatesTopic, "foreign", "someone-else")

	_, err := client.GetTemplateById("foreign", previewToken())

	if !errors.Is(err, lib.ErrAccessDenied) {
		t.Fatalf("err = %v, want access denied", err)
	}
}

func TestGetTemplateByIdAnswersAStandardTemplateForEveryone(t *testing.T) {
	driver := &templateDriverStub{templates: listedTemplates(), folders: []string{"custom-folder", "group-folder"}}
	client, _ := templateClient(driver)

	template, err := client.GetTemplateById("standard", previewToken())
	if err != nil {
		t.Fatal(err)
	}

	if template.Own || template.MayAdministrate {
		t.Errorf("template = %+v, want a standard template", template)
	}
}

// Rendering a stored template by its id is a read of that template, so it is checked
// like every other read.
func TestPreviewAndPreviewByIdRefuseAnOwnTemplateTheCallerMayNotRead(t *testing.T) {
	calls := map[string]func(c *Client) error{
		"preview of a stored template": func(c *Client) error {
			_, _, err := c.PreviewTemplate(lib.TemplatePreviewRequest{TemplateId: "foreign"}, false, previewToken())
			return err
		},
		"stored preview file": func(c *Client) error {
			_, _, _, err := c.GetTemplatePreviewById("foreign", previewToken())
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			driver := &templateDriverStub{byId: map[string]string{"foreign": "custom-folder"}}
			client, permissions := templateClient(driver)
			permissions.own(TemplatesTopic, "foreign", "someone-else")

			if err := call(client); !errors.Is(err, lib.ErrAccessDenied) {
				t.Fatalf("err = %v, want access denied", err)
			}
			if len(driver.rendered) != 0 {
				t.Error("nothing may be rendered without the permission")
			}
		})
	}
}

// A report names its template by name, and that is what the engine resolves, so the
// check cannot go by the id the report carries.
func TestReportTemplateIsCheckedByNameAndNotById(t *testing.T) {
	driver := &templateDriverStub{templates: listedTemplates(), folders: []string{"custom-folder", "group-folder"}}
	client, permissions := templateClient(driver)
	permissions.own(TemplatesTopic, "mine", "u1")
	permissions.own(TemplatesTopic, "foreign", "someone-else")

	if err := client.assertReportTemplateReadable("Meine", previewToken()); err != nil {
		t.Fatalf("own template refused: %v", err)
	}
	if err := client.assertReportTemplateReadable("Standard", previewToken()); err != nil {
		t.Fatalf("standard template refused: %v", err)
	}
	if err := client.assertReportTemplateReadable("Fremde", previewToken()); !errors.Is(err, lib.ErrAccessDenied) {
		t.Fatalf("err = %v, want access denied for a template of another author", err)
	}
}
