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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/device_repository"
	"github.com/go-resty/resty/v2"
)

const twoThings = `[
 {"id":"thing-a","name":"Meter A","kind":"meter","device_links":[
   {"id":"l1","device_id":"dev-1","from":"2026-01-01T00:00:00Z","until":"2026-03-01T00:00:00Z","readings":[{"service_id":"s","column":"c","from_value":0,"until_value":1234.5}]},
   {"id":"l2","device_id":"dev-1","from":"2026-03-01T00:00:00Z","until":null,"readings":[{"service_id":"s","column":"c","from_value":0}]}]},
 {"id":"thing-b","name":"Pump","kind":"","device_links":[]}]`

func thingClient(t *testing.T, body string) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/device-repository/things" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Total-Count", "2")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Client{DeviceRepository: &device_repository.Client{BaseUrl: srv.URL, HttpClient: resty.New()}}
}

func thingReportData() map[string]lib.ReportObject {
	return map[string]lib.ReportObject{
		"things": {DataType: lib.DataType{Name: "things", ValueType: "object"}, ThingQuery: &lib.ThingQuery{}},
	}
}

func TestSetReportFileDataResolvesAThingQueryToTheMeters(t *testing.T) {
	client := thingClient(t, twoThings)
	got, err := client.setReportFileData(thingReportData(), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result, ok := got["things"].(lib.ThingResult)
	if !ok || len(result.Things) != 1 || result.Things[0].Id != "thing-a" || len(result.Things[0].DeviceLinks) != 2 {
		t.Fatalf("things = %#v", got["things"])
	}
	encoded, _ := json.Marshal(result)
	for _, want := range []string{`"device_links"`, `"until":null`, `"until_value":1234.5`, `"kind":"meter"`} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("%s missing in %s", want, encoded)
		}
	}
}

func TestSetReportFileDataNamesTheObjectOfAFailedThingQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	client := &Client{DeviceRepository: &device_repository.Client{BaseUrl: srv.URL, HttpClient: resty.New()}}
	_, err := client.setReportFileData(thingReportData(), testToken(t, "user-1"), "report-1")
	if err == nil || !strings.Contains(err.Error(), "report object things") || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v", err)
	}
}

func TestThingQueryWithoutADeviceRepositoryFails(t *testing.T) {
	_, err := (&Client{}).thingData("t", lib.ThingQuery{})
	if err == nil {
		t.Error("expected an error")
	}
}
