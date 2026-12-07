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

package jsreport

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/go-resty/resty/v2"
)

// stubJSReport answers every request with the given status and body.
func stubJSReport(t *testing.T, status int, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseUrl: srv.URL, HttpClient: resty.New()}
}

// jsreport answers a request it does not accept with 401 and an empty body. That
// used to be unmarshalled, which reported a json error and hid the real cause.
func TestUnauthorizedIsReportedAsSuchNotAsAJSONError(t *testing.T) {
	cases := map[string]func(c *Client) error{
		"GetTemplates": func(c *Client) error {
			_, err := c.GetTemplates("Bearer t")
			return err
		},
		"GetTemplateById": func(c *Client) error {
			_, err := c.GetTemplateById("t1", "Bearer t")
			return err
		},
		"GetTemplatePreview": func(c *Client) error {
			_, _, _, err := c.GetTemplatePreview("t1", "Bearer t")
			return err
		},
		"GetReportContent": func(c *Client) error {
			_, _, _, err := c.GetReportContent("r1", "Bearer t")
			return err
		},
		"CreateReport": func(c *Client) error {
			_, _, _, _, err := c.CreateReport("report", "template", nil, "Bearer t")
			return err
		},
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			err := call(stubJSReport(t, http.StatusUnauthorized, ""))
			if !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("err = %v, want ErrUnauthorized", err)
			}
			// the api layer recognises the shared sentinel to answer with 401
			if !errors.Is(err, lib.ErrUnauthorized) {
				t.Errorf("err = %v, want it to wrap lib.ErrUnauthorized", err)
			}
			if strings.Contains(err.Error(), "JSON") || strings.Contains(err.Error(), "json") {
				t.Errorf("err = %q, want it to not blame the json", err)
			}
		})
	}
}

func TestDeleteCreatedReportFileAcceptsAFileJSReportDoesNotKnow(t *testing.T) {
	client := stubJSReport(t, http.StatusNotFound, `{"error":{"message":"Report f1 not found"}}`)

	if err := client.DeleteCreatedReportFile("f1", "Bearer t"); err != nil {
		t.Errorf("err = %v, want nil for a file that is already gone", err)
	}
}

func TestDeleteCreatedReportFileReportsARejectedToken(t *testing.T) {
	client := stubJSReport(t, http.StatusUnauthorized, "")

	err := client.DeleteCreatedReportFile("f1", "Bearer t")

	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
	// it used to build the error from an empty body, losing the message entirely
	if err.Error() == "" {
		t.Error("error has no message")
	}
}

func TestDeleteCreatedReportFileDeletesTheFile(t *testing.T) {
	client := stubJSReport(t, http.StatusNoContent, "")

	if err := client.DeleteCreatedReportFile("f1", "Bearer t"); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGetTemplatesReportsTheStatusOfAFailedRequest(t *testing.T) {
	client := stubJSReport(t, http.StatusInternalServerError, "")

	_, err := client.GetTemplates("Bearer t")

	if err == nil {
		t.Fatal("got no error for a 500, want one")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("err = %q, want it to name the status", err)
	}
}

func TestGetTemplatesPassesOnTheJSReportErrorMessage(t *testing.T) {
	client := stubJSReport(t, http.StatusBadRequest, `{"message":"bad request","error":{"message":"template name is required"}}`)

	_, err := client.GetTemplates("Bearer t")

	if err == nil {
		t.Fatal("got no error, want one")
	}
	if !strings.Contains(err.Error(), "template name is required") {
		t.Errorf("err = %q, want it to carry the message of jsreport", err)
	}
}

func TestGetTemplatesReadsTheTemplateList(t *testing.T) {
	client := stubJSReport(t, http.StatusOK,
		`{"value":[{"_id":"t1","name":"Consumption","recipe":"chrome-pdf"},{"_id":"t2","name":"Sheet","recipe":"xlsx"}]}`)

	templates, err := client.GetTemplates("Bearer t")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(templates) != 2 {
		t.Fatalf("got %d templates, want 2", len(templates))
	}
	if templates[0].Id != "t1" || templates[0].Name != "Consumption" {
		t.Errorf("got %+v, want the first template", templates[0])
	}
	if templates[0].Type != "PDF" {
		t.Errorf("type = %q, want %q", templates[0].Type, "PDF")
	}
	if templates[1].Type != "Excel" {
		t.Errorf("type = %q, want %q", templates[1].Type, "Excel")
	}
}

// The folder tells a caller's own template from a standard one, so the list asks for it.
func TestGetTemplatesReadsTheFolderOfEachTemplate(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"value":[{"_id":"t1","name":"Own","recipe":"chrome-pdf","folder":{"shortid":"sub-g1"}}]}`))
	}))
	t.Cleanup(srv.Close)
	client := &Client{BaseUrl: srv.URL, HttpClient: resty.New()}

	templates, err := client.GetTemplates("Bearer t")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(asked, "folder") {
		t.Errorf("query = %q, want the folder selected", asked)
	}
	if len(templates) != 1 || templates[0].FolderShortId != "sub-g1" {
		t.Errorf("got %+v, want the folder of the template", templates)
	}
}

func TestGetTemplatesReportsAnUnparsableBody(t *testing.T) {
	client := stubJSReport(t, http.StatusOK, "not json")

	if _, err := client.GetTemplates("Bearer t"); err == nil {
		t.Error("got no error for a body that is not json, want one")
	}
}

func TestCreateReportReadsTheHeadersOfTheCreatedFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Report-Id", "f1")
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Permanent-Link", "http://jsreport/reports/f1")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	client := &Client{BaseUrl: srv.URL, HttpClient: resty.New()}

	id, contentType, link, nothingToSend, err := client.CreateReport("report", "template", nil, "Bearer t")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "f1" {
		t.Errorf("id = %q, want %q", id, "f1")
	}
	if contentType != "application/pdf" {
		t.Errorf("content type = %q, want %q", contentType, "application/pdf")
	}
	if link != "http://jsreport/reports/f1" {
		t.Errorf("link = %q, want the permanent link", link)
	}
	if nothingToSend {
		t.Error("nothingToSend = true without the header")
	}
}

func TestCreateReportReadsTheNothingToSendHeader(t *testing.T) {
	for header, want := range map[string]bool{"true": true, "TRUE": true, "false": false, "": false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Report-Id", "f1")
			if header != "" {
				w.Header().Set(NothingToSendHeader, header)
			}
			w.WriteHeader(http.StatusOK)
		}))
		client := &Client{BaseUrl: srv.URL, HttpClient: resty.New()}

		_, _, _, got, err := client.CreateReport("report", "template", nil, "Bearer t")

		srv.Close()
		if err != nil {
			t.Fatalf("header %q: unexpected error: %v", header, err)
		}
		if got != want {
			t.Errorf("header %q: nothingToSend = %v, want %v", header, got, want)
		}
	}
}

// assetStub answers the template list and the two asset reads of a description lookup.
// Every asset request is recorded as its raw query.
type assetStub struct {
	mu          sync.Mutex
	assetQuery  []string
	templates   string
	names       string
	contentBody func(filter string) (int, string)
}

func (a *assetStub) client(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/odata/templates"):
			_, _ = w.Write([]byte(a.templates))
		case r.URL.Path == "/odata/assets":
			a.mu.Lock()
			a.assetQuery = append(a.assetQuery, r.URL.RawQuery)
			a.mu.Unlock()
			if r.URL.Query().Get("$filter") == "" {
				_, _ = w.Write([]byte(a.names))
				return
			}
			status, body := a.contentBody(r.URL.Query().Get("$filter"))
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseUrl: srv.URL, HttpClient: resty.New()}
}

func b64(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }

const descriptionTemplates = `{"value":[
 {"_id":"t1","name":"Alpha","recipe":"chrome-pdf","folder":{"shortid":"f1"}},
 {"_id":"t2","name":"Beta","recipe":"chrome-pdf","folder":{"shortid":"f1"}},
 {"_id":"t3","name":"Gamma","recipe":"chrome-pdf","folder":{"shortid":"f1"}}]}`

func TestGetTemplatesAttachesTheDescriptionFromTheAssetNextToIt(t *testing.T) {
	stub := &assetStub{
		templates: descriptionTemplates,
		// Gamma's asset lies in another folder, the script is no description at all
		names: `{"value":[
 {"_id":"a1","name":"Alpha.description.txt","folder":{"shortid":"f1"}},
 {"_id":"a3","name":"Gamma.description.txt","folder":{"shortid":"other"}},
 {"_id":"a9","name":"big.js","folder":{"shortid":"f1"}}]}`,
		// answers for every id it is asked for, as jsreport would
		contentBody: func(filter string) (int, string) {
			// Gamma's asset always comes back, as jsreport answers a name filter with the
			// entities of every folder the caller may read
			found := []string{`{"_id":"a3","name":"Gamma.description.txt","folder":{"shortid":"other"},"content":"` + b64("falsch") + `"}`}
			if strings.Contains(filter, "Alpha.description.txt") {
				found = append(found, `{"_id":"a1","name":"Alpha.description.txt","folder":{"shortid":"f1"},"content":"`+b64("Zählt den Verbrauch")+`"}`)
			}
			return http.StatusOK, `{"value":[` + strings.Join(found, ",") + `]}`
		},
	}

	templates, err := stub.client(t).GetTemplates("Bearer t")

	if err != nil {
		t.Fatal(err)
	}
	got := []string{templates[0].Description, templates[1].Description, templates[2].Description}
	want := []string{"Zählt den Verbrauch", "", ""}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("description of template %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// A script asset of more than 500 KB lies in the standard folder, so no request may
// read the content of assets it did not pick by id.
func TestGetTemplatesNeverReadsTheContentOfAllAssets(t *testing.T) {
	stub := &assetStub{
		templates: descriptionTemplates,
		names: `{"value":[
 {"_id":"a1","name":"Alpha.description.txt","folder":{"shortid":"f1"}},
 {"_id":"a3","name":"Other.description.txt","folder":{"shortid":"f1"}},
 {"_id":"a9","name":"big.js","folder":{"shortid":"f1"}}]}`,
		contentBody: func(string) (int, string) { return http.StatusOK, `{"value":[]}` },
	}

	if _, err := stub.client(t).GetTemplates("Bearer t"); err != nil {
		t.Fatal(err)
	}

	if len(stub.assetQuery) != 2 {
		t.Fatalf("asset queries = %v, want the name listing and one content request", stub.assetQuery)
	}
	for _, raw := range stub.assetQuery {
		query, _ := url.ParseQuery(raw)
		if strings.Contains(query.Get("$select"), "content") {
			if filter := query.Get("$filter"); !strings.Contains(filter, "Alpha.description.txt") ||
				strings.Contains(filter, "big.js") || strings.Contains(filter, "Other.description.txt") {
				t.Errorf("content was read with filter %q, want only the description asset", filter)
			}
		}
	}
}

func TestGetTemplatesFetchesDescriptionsInBatches(t *testing.T) {
	var names, entries []string
	for i := 0; i < 120; i++ {
		names = append(names, fmt.Sprintf(`{"_id":"a%d","name":"T%d.description.txt","folder":{"shortid":"f1"}}`, i, i))
		entries = append(entries, fmt.Sprintf(`{"_id":"t%d","name":"T%d","recipe":"xlsx","folder":{"shortid":"f1"}}`, i, i))
	}
	stub := &assetStub{
		templates: `{"value":[` + strings.Join(entries, ",") + `]}`,
		names:     `{"value":[` + strings.Join(names, ",") + `]}`,
		contentBody: func(filter string) (int, string) {
			if n := strings.Count(filter, " or ") + 1; n > descriptionBatchSize {
				t.Errorf("a filter names %d assets, want at most %d", n, descriptionBatchSize)
			}
			return http.StatusOK, `{"value":[]}`
		},
	}

	if _, err := stub.client(t).GetTemplates("Bearer t"); err != nil {
		t.Fatal(err)
	}

	if len(stub.assetQuery) != 1+3 {
		t.Errorf("%d asset queries, want the listing and three batches", len(stub.assetQuery))
	}
}

func TestGetTemplatesSurvivesAFailingDescriptionLookup(t *testing.T) {
	list := `{"value":[{"_id":"a1","name":"Alpha.description.txt","folder":{"shortid":"f1"}}]}`
	cases := map[string]*assetStub{
		"listing is no json": {
			names:       `not json`,
			contentBody: func(string) (int, string) { return http.StatusOK, `{"value":[]}` },
		},
		"content is refused": {
			names:       list,
			contentBody: func(string) (int, string) { return http.StatusForbidden, `{"error":{"message":"Permission denied"}}` },
		},
		"content is no json": {
			names:       list,
			contentBody: func(string) (int, string) { return http.StatusOK, `nope` },
		},
	}
	for name, stub := range cases {
		t.Run(name, func(t *testing.T) {
			stub.templates = descriptionTemplates

			templates, err := stub.client(t).GetTemplates("Bearer t")

			if err != nil {
				t.Fatalf("err = %v, want the list without descriptions", err)
			}
			if len(templates) != 3 || templates[0].Description != "" {
				t.Errorf("templates = %+v, want all three without a description", templates)
			}
		})
	}
}

func TestGetTemplateByIdAttachesTheDescription(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/odata/templates('t1')":
			_, _ = w.Write([]byte(`{"_id":"t1","name":"Alpha","recipe":"xlsx","data":{"shortid":"d"},"folder":{"shortid":"f1"}}`))
		case "/odata/data":
			_, _ = w.Write([]byte(`{"value":[{"_id":"d1","name":"Alpha data","dataJson":"{}"}]}`))
		case "/odata/assets":
			if r.URL.Query().Get("$filter") == "" {
				_, _ = w.Write([]byte(`{"value":[{"_id":"a1","name":"Alpha.description.txt","folder":{"shortid":"f1"}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"value":[{"_id":"a1","name":"Alpha.description.txt","folder":{"shortid":"f1"},"content":"` + b64("Eine Tabelle") + `"}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	client := &Client{BaseUrl: srv.URL, HttpClient: resty.New()}

	template, err := client.GetTemplateById("t1", "Bearer t")

	if err != nil {
		t.Fatal(err)
	}
	if template.Description != "Eine Tabelle" {
		t.Errorf("description = %q, want %q", template.Description, "Eine Tabelle")
	}
}

func TestGetTemplatesAttachesTheTitleFromTheAssetNextToIt(t *testing.T) {
	stub := &assetStub{
		templates: descriptionTemplates,
		// Beta has no title, Gamma's title asset lies in another folder
		names: `{"value":[
 {"_id":"a1","name":"Alpha.title.txt","folder":{"shortid":"f1"}},
 {"_id":"a3","name":"Gamma.title.txt","folder":{"shortid":"other"}}]}`,
		contentBody: func(filter string) (int, string) {
			found := []string{`{"_id":"a3","name":"Gamma.title.txt","folder":{"shortid":"other"},"content":"` + b64("falsch") + `"}`}
			if strings.Contains(filter, "Alpha.title.txt") {
				found = append(found, `{"_id":"a1","name":"Alpha.title.txt","folder":{"shortid":"f1"},"content":"`+b64("Gerätezustand")+`"}`)
			}
			return http.StatusOK, `{"value":[` + strings.Join(found, ",") + `]}`
		},
	}

	templates, err := stub.client(t).GetTemplates("Bearer t")

	if err != nil {
		t.Fatal(err)
	}
	got := []string{templates[0].Title, templates[1].Title, templates[2].Title}
	want := []string{"Gerätezustand", "", ""}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("title of template %d = %q, want %q", i, got[i], want[i])
		}
	}
	if templates[0].Name != "Alpha" {
		t.Errorf("name = %q, want the identifier to stay", templates[0].Name)
	}
}

func TestGetTemplatesReadsDescriptionAndTitleWithOneContentRequest(t *testing.T) {
	stub := &assetStub{
		templates: descriptionTemplates,
		names: `{"value":[
 {"_id":"a1","name":"Alpha.description.txt","folder":{"shortid":"f1"}},
 {"_id":"a2","name":"Alpha.title.txt","folder":{"shortid":"f1"}},
 {"_id":"a3","name":"Beta.title.txt","folder":{"shortid":"f1"}}]}`,
		contentBody: func(filter string) (int, string) {
			return http.StatusOK, `{"value":[
 {"_id":"a1","name":"Alpha.description.txt","folder":{"shortid":"f1"},"content":"` + b64("Zählt den Verbrauch") + `"},
 {"_id":"a2","name":"Alpha.title.txt","folder":{"shortid":"f1"},"content":"` + b64("Verbrauch") + `"},
 {"_id":"a3","name":"Beta.title.txt","folder":{"shortid":"f1"},"content":"` + b64("Zustand") + `"}]}`
		},
	}

	templates, err := stub.client(t).GetTemplates("Bearer t")

	if err != nil {
		t.Fatal(err)
	}
	if len(stub.assetQuery) != 2 {
		t.Errorf("asset queries = %v, want the name listing and one content request", stub.assetQuery)
	}
	if templates[0].Description != "Zählt den Verbrauch" || templates[0].Title != "Verbrauch" {
		t.Errorf("alpha = %+v, want description and title", templates[0])
	}
	if templates[1].Description != "" || templates[1].Title != "Zustand" {
		t.Errorf("beta = %+v, want the title only", templates[1])
	}
}
