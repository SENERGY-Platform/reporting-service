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
	"testing"

	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/config"
)

// previewDriver is a driver that can render inline and records what it was given.
type previewDriver struct {
	fakeDriver
	source   lib.TemplateSource
	rendered []lib.PreviewRender
	data     map[string]interface{}
}

func (d *previewDriver) FindFolderShortId(string, string) (string, error) { return "f", nil }
func (d *previewDriver) FindSubfolderShortId(string, string, string) (string, error) {
	return "fsub", nil
}
func (d *previewDriver) CreateTemplate(string, lib.TemplateInput, string) (lib.Template, error) {
	return lib.Template{}, nil
}
func (d *previewDriver) UpdateTemplate(string, string, lib.TemplateInput, string) (lib.Template, error) {
	return lib.Template{}, nil
}
func (d *previewDriver) DeleteTemplate(string, string, string) error { return nil }
func (d *previewDriver) GetTemplateSource(string, string) (lib.TemplateSource, error) {
	return d.source, nil
}
func (d *previewDriver) RenderInline(render lib.PreviewRender, data map[string]interface{}, _ string) ([]byte, string, error) {
	d.rendered = append(d.rendered, render)
	d.data = data
	return []byte("PNG"), "image/png", nil
}

func previewClient(driver ReportingDriver) *Client {
	return &Client{Driver: driver, Config: &config.Config{Templates: config.TemplateConfig{GroupClaim: "group"}}}
}

func previewToken() string { return groupToken("g1") }

// groupToken is an unsigned token whose group claim is group, empty for none.
func groupToken(group string) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	claims := map[string]any{"sub": "u1"}
	if group != "" {
		claims["group"] = group
	}
	return "Bearer " + enc(map[string]string{"alg": "none"}) + "." + enc(claims) + ".sig"
}

func TestPreviewFillsTheDataLikeARunAndStoresNothing(t *testing.T) {
	driver := &previewDriver{}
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
	driver := &previewDriver{}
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
	driver := &previewDriver{source: lib.TemplateSource{Recipe: "html-to-xlsx", Content: "stored"}}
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

func TestCreateTemplateLooksTheGroupFolderUpBelowTheConfiguredOne(t *testing.T) {
	driver := &folderDriver{}
	client := &Client{Driver: driver, Config: &config.Config{Templates: config.TemplateConfig{Folder: "custom_reports", AuthorRole: "r", GroupClaim: "group"}}}

	if _, err := client.CreateTemplate(lib.TemplateInput{Name: "n"}, previewToken()); err != nil {
		t.Fatal(err)
	}

	if driver.looked != "custom_reports" || driver.parent != "folder-short" || driver.group != "g1" || driver.createdIn != "sub-g1" {
		t.Errorf("looked up %q, then %q below %q, created in %q", driver.looked, driver.group, driver.parent, driver.createdIn)
	}
}

type folderDriver struct {
	previewDriver
	looked    string
	parent    string
	group     string
	createdIn string
	updatedIn string
	deletedIn string
}

func (d *folderDriver) UpdateTemplate(folder string, _ string, _ lib.TemplateInput, _ string) (lib.Template, error) {
	d.updatedIn = folder
	return lib.Template{}, nil
}
func (d *folderDriver) DeleteTemplate(folder string, _ string, _ string) error {
	d.deletedIn = folder
	return nil
}

// A change is checked against the caller's group folder, so it is looked up first.
func TestUpdateAndDeleteAreCheckedAgainstTheGroupFolder(t *testing.T) {
	driver := &folderDriver{}
	client := &Client{Driver: driver, Config: &config.Config{Templates: config.TemplateConfig{Folder: "custom_reports", AuthorRole: "r", GroupClaim: "group"}}}

	if _, err := client.UpdateTemplate("t1", lib.TemplateInput{Name: "n"}, previewToken()); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteTemplate("t1", previewToken()); err != nil {
		t.Fatal(err)
	}

	if driver.looked != "custom_reports" || driver.updatedIn != "sub-g1" || driver.deletedIn != "sub-g1" {
		t.Errorf("looked up %q, updated in %q, deleted in %q", driver.looked, driver.updatedIn, driver.deletedIn)
	}
}

func (d *folderDriver) FindFolderShortId(name string, _ string) (string, error) {
	d.looked = name
	return "folder-short", nil
}
func (d *folderDriver) FindSubfolderShortId(parent string, name string, _ string) (string, error) {
	d.parent = parent
	d.group = name
	return "sub-" + name, nil
}
func (d *folderDriver) CreateTemplate(folder string, _ lib.TemplateInput, _ string) (lib.Template, error) {
	d.createdIn = folder
	return lib.Template{}, nil
}

func TestWithoutAGroupClaimNoFolderIsLookedUp(t *testing.T) {
	driver := &folderDriver{}
	client := &Client{Driver: driver, Config: &config.Config{Templates: config.TemplateConfig{Folder: "custom_reports", AuthorRole: "r", GroupClaim: "group"}}}

	_, createErr := client.CreateTemplate(lib.TemplateInput{Name: "n"}, groupToken(""))
	_, updateErr := client.UpdateTemplate("t1", lib.TemplateInput{Name: "n"}, groupToken(""))
	deleteErr := client.DeleteTemplate("t1", groupToken(""))

	for _, err := range []error{createErr, updateErr, deleteErr} {
		if !errors.Is(err, lib.ErrNoReportGroup) {
			t.Errorf("err = %v, want no report group", err)
		}
	}
	if driver.looked != "" || driver.createdIn != "" {
		t.Errorf("looked up %q and created in %q, want nothing", driver.looked, driver.createdIn)
	}
}

// listDriver answers the template list with templates in the folders it is given.
type listDriver struct {
	folderDriver
	templates []lib.Template
	folderErr error
}

func (d *listDriver) GetTemplates(string) ([]lib.Template, error) {
	return append([]lib.Template(nil), d.templates...), nil
}

func (d *listDriver) FindSubfolderShortId(parent string, name string, auth string) (string, error) {
	if d.folderErr != nil {
		return "", d.folderErr
	}
	return d.folderDriver.FindSubfolderShortId(parent, name, auth)
}

func listedTemplates() []lib.Template {
	return []lib.Template{
		{Id: "t1", Name: "Standard", FolderShortId: "senergy-reports"},
		{Id: "t2", Name: "Own", FolderShortId: "sub-g1"},
	}
}

func templatesConfig() *config.Config {
	return &config.Config{Templates: config.TemplateConfig{Folder: "custom_reports", AuthorRole: "r", GroupClaim: "group"}}
}

// The list says which templates the caller may change and delete.
func TestTemplateListMarksTheTemplatesOfTheCallersFolder(t *testing.T) {
	client := &Client{Driver: &listDriver{templates: listedTemplates()}, Config: templatesConfig()}

	templates, err := client.GetTemplates(previewToken())

	if err != nil {
		t.Fatal(err)
	}
	if len(templates) != 2 {
		t.Fatalf("got %d templates, want 2", len(templates))
	}
	if templates[0].Own {
		t.Errorf("template %q is marked as own, want a standard template", templates[0].Id)
	}
	if !templates[1].Own {
		t.Errorf("template %q is not marked as own", templates[1].Id)
	}
}

// A reader without a group folder still gets the list, with nothing of their own.
func TestTemplateListWithoutAReadableFolderMarksNothing(t *testing.T) {
	cases := map[string]struct {
		client *Client
		token  string
	}{
		"templates not configured": {&Client{Driver: &listDriver{templates: listedTemplates()}, Config: &config.Config{}}, previewToken()},
		"no group claim":           {&Client{Driver: &listDriver{templates: listedTemplates()}, Config: templatesConfig()}, groupToken("")},
		"folder not readable": {&Client{
			Driver: &listDriver{templates: listedTemplates(), folderErr: lib.ErrTemplateFolderAccess},
			Config: templatesConfig(),
		}, previewToken()},
		"driver cannot write templates": {&Client{Driver: &listOnlyDriver{templates: listedTemplates()}, Config: templatesConfig()}, previewToken()},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			templates, err := c.client.GetTemplates(c.token)
			if err != nil {
				t.Fatal(err)
			}
			if len(templates) != 2 {
				t.Fatalf("got %d templates, want 2", len(templates))
			}
			for _, template := range templates {
				if template.Own {
					t.Errorf("template %q is marked as own", template.Id)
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
