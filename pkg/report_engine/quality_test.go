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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/connection_log"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/device_manager"
	jsreportModels "github.com/SENERGY-Platform/reporting-service/pkg/apis/jsreport/models"
	"github.com/go-resty/resty/v2"
)

const qualityAnswer = `{
  "since": "2026-11-26T12:00:00Z", "until": "2026-12-03T12:00:00Z", "timezone": "Europe/Berlin",
  "thresholds": {"flap_max_changes": 3, "flap_window_seconds": 300, "work_hours_start": 6, "work_hours_end": 18, "daytime_share": 0.9, "daytime_min_outages": 3},
  "devices": [
    {"id": "dev-flap", "no_data": false, "changes": 12, "last_change": "2026-12-03T11:00:00Z", "connected_at_end": true, "flapping": true, "flapping_max_changes_in_window": 5, "daytime_only": false, "daytime_share": 0.2, "outages": 6, "daytime_outages": 1},
    {"id": "dev-nodata", "no_data": true, "changes": 0, "last_change": null, "connected_at_end": null, "flapping": false, "flapping_max_changes_in_window": 0, "daytime_only": false, "daytime_share": 0, "outages": 0, "daytime_outages": 0},
    {"id": "dev-ok", "no_data": false, "changes": 2, "last_change": "2026-12-01T08:00:00Z", "connected_at_end": true, "flapping": false, "flapping_max_changes_in_window": 1, "daytime_only": false, "daytime_share": 0, "outages": 0, "daytime_outages": 0}
  ]
}`

type qualityFake struct {
	mu            sync.Mutex
	listBody      string
	devicesBody   string
	qualityStatus int
	qualityCalls  int
	qualityBody   map[string]any
	qualityAnswer string
}

func (f *qualityFake) client(t *testing.T, now time.Time) *Client {
	devices := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(f.devicesBody))
	}))
	logs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/connection-log/historical/query/list":
			_, _ = w.Write([]byte(f.listBody))
		case "/connection-log/historical/query/connection-quality":
			f.qualityCalls++
			_ = json.Unmarshal(body, &f.qualityBody)
			w.WriteHeader(f.qualityStatus)
			_, _ = w.Write([]byte(f.qualityAnswer))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(devices.Close)
	t.Cleanup(logs.Close)
	return &Client{
		DeviceManager: &device_manager.Client{BaseUrl: devices.URL, HttpClient: resty.New()},
		ConnectionLog: &connection_log.Client{BaseUrl: logs.URL, HttpClient: resty.New()},
		now:           func() time.Time { return now },
	}
}

func newQualityFake() *qualityFake {
	// dev-nodata has no entry in the history answer, as a device without any history.
	return &qualityFake{
		qualityStatus: http.StatusOK,
		qualityAnswer: qualityAnswer,
		devicesBody:   `[{"id":"dev-flap","name":"Flapper"},{"id":"dev-nodata","name":"Silent"},{"id":"dev-ok","name":"Fine"}]`,
		listBody: `[{"id":"dev-flap","states":[{"time":"2026-12-03T11:00:00Z","connected":true}],"prev_state":{"connected":false}},
		             {"id":"dev-ok","states":[]}]`,
	}
}

func deviceReportData(query lib.DeviceQuery) map[string]lib.ReportObject {
	return map[string]lib.ReportObject{
		"devices": {DataType: lib.DataType{Name: "devices", ValueType: "array"}, DeviceQuery: &query},
	}
}

func str(s string) *string { return &s }
func yes() *bool           { v := true; return &v }

func TestDeviceQueryWithQualityKeepsADeviceWithoutData(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	fake := newQualityFake()
	got, err := fake.client(t, now).setReportFileData(deviceReportData(lib.DeviceQuery{Last: str("7d"), WithConnectionQuality: yes()}), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result, ok := got["devices"].(jsreportModels.DeviceQualityResult)
	if !ok {
		t.Fatalf("devices = %#v", got["devices"])
	}
	byId := map[string]jsreportModels.DeviceState{}
	for _, d := range result.Devices {
		byId[d.Id] = d
	}
	if len(byId) != 3 {
		t.Fatalf("devices = %d, want all three", len(byId))
	}
	if q := byId["dev-nodata"].Quality; q == nil || !q.NoData || q.ConnectedAtEnd != nil || q.LastChange != nil {
		t.Errorf("no_data device = %+v", byId["dev-nodata"].Quality)
	}
	if q := byId["dev-flap"].Quality; q == nil || !q.Flapping || q.FlappingMaxChangesInWindow != 5 || q.Outages != 6 {
		t.Errorf("flapping device = %+v", byId["dev-flap"].Quality)
	}
	if q := byId["dev-ok"].Quality; q == nil || q.Flapping || q.NoData || q.ConnectedAtEnd == nil || !*q.ConnectedAtEnd {
		t.Errorf("device without finding = %+v", byId["dev-ok"].Quality)
	}
	if byId["dev-flap"].DisplayName != "Flapper" || len(byId["dev-flap"].LogHistory.Values) != 2 {
		t.Errorf("the existing fields changed: %+v", byId["dev-flap"])
	}
	if result.Thresholds == nil || result.Thresholds.FlapMaxChanges != 3 || result.Timezone != "Europe/Berlin" {
		t.Errorf("thresholds = %+v, timezone = %q", result.Thresholds, result.Timezone)
	}
	raw, _ := json.Marshal(got["devices"])
	if !strings.Contains(string(raw), `"thresholds":{"flap_max_changes":3`) || strings.Count(string(raw), "flap_max_changes") != 1 {
		t.Errorf("thresholds must appear once: %s", raw)
	}
}

func TestDeviceQueryQualityCoversTheSamePeriodAsTheHistory(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	fake := newQualityFake()
	got, err := fake.client(t, now).setReportFileData(deviceReportData(lib.DeviceQuery{Last: str("7d"), WithConnectionQuality: yes()}), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	since, until := fake.qualityBody["since"], fake.qualityBody["until"]
	if since != "2026-11-26T12:00:00Z" || until != "2026-12-03T12:00:00Z" {
		t.Errorf("since = %v, until = %v", since, until)
	}
	// the history's first value is cut at the start of the quality period
	flap := got["devices"].(jsreportModels.DeviceQualityResult).Devices[0]
	if first := flap.LogHistory.Values[0][0]; first != now.Add(-7*24*time.Hour).Unix() {
		t.Errorf("history starts at %v, want the quality since %d", first, now.Add(-7*24*time.Hour).Unix())
	}
	ids, _ := fake.qualityBody["ids"].([]any)
	if len(ids) != 3 {
		t.Errorf("ids = %v", ids)
	}
}

func TestDeviceQueryWithoutQualityDoesNotCallIt(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for name, flag := range map[string]*bool{"unset": nil, "false": new(bool)} {
		t.Run(name, func(t *testing.T) {
			fake := newQualityFake()
			got, err := fake.client(t, now).setReportFileData(deviceReportData(lib.DeviceQuery{Last: str("7d"), WithConnectionQuality: flag}), testToken(t, "user-1"), "report-1")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if fake.qualityCalls != 0 {
				t.Errorf("quality was called %d times", fake.qualityCalls)
			}
			list, ok := got["devices"].([]jsreportModels.DeviceState)
			if !ok || len(list) != 2 {
				t.Fatalf("devices = %#v, want the plain list of the devices with a history", got["devices"])
			}
			raw, _ := json.Marshal(list)
			if strings.Contains(string(raw), "quality") {
				t.Errorf("a plain result must not carry quality: %s", raw)
			}
		})
	}
}

func TestDeviceQueryQualityFailureFailsTheRun(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	fake := newQualityFake()
	fake.qualityStatus = http.StatusInternalServerError
	got, err := fake.client(t, now).setReportFileData(deviceReportData(lib.DeviceQuery{Last: str("7d"), WithConnectionQuality: yes()}), testToken(t, "user-1"), "report-1")
	if err == nil || !strings.Contains(err.Error(), "report object devices") || !strings.Contains(err.Error(), "connection quality") {
		t.Errorf("err = %v", err)
	}
	if got != nil {
		t.Errorf("a failed run must not return data: %v", got)
	}
}

// A run with no readable device still has to carry the period and the thresholds. Skipping the
// call there produced a successful, empty report that reads like a plant without findings.
func TestDeviceQueryWithQualityAsksEvenWithoutDevices(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	fake := newQualityFake()
	fake.devicesBody = `[]`
	fake.listBody = `[]`
	fake.qualityAnswer = `{"since": "2026-11-26T12:00:00Z", "until": "2026-12-03T12:00:00Z", "timezone": "Europe/Berlin",
	  "thresholds": {"flap_max_changes": 3, "flap_window_seconds": 300, "work_hours_start": 6, "work_hours_end": 18, "daytime_share": 0.9, "daytime_min_outages": 3},
	  "devices": []}`
	got, err := fake.client(t, now).setReportFileData(deviceReportData(lib.DeviceQuery{Last: str("7d"), WithConnectionQuality: yes()}), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fake.qualityCalls != 1 {
		t.Fatalf("quality was called %d times, want once", fake.qualityCalls)
	}
	result, ok := got["devices"].(jsreportModels.DeviceQualityResult)
	if !ok {
		t.Fatalf("devices = %#v", got["devices"])
	}
	if len(result.Devices) != 0 {
		t.Errorf("devices = %v, want none", result.Devices)
	}
	if result.Thresholds == nil || result.Timezone != "Europe/Berlin" || result.Since == "" || result.Until == "" {
		t.Errorf("period and thresholds are missing: %+v", result)
	}
}

// The device this branch exists for has no history at all, and a template that counts the
// entries must not meet a null there.
func TestDeviceQueryWithQualityGivesAnEmptyHistoryAsAList(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	got, err := newQualityFake().client(t, now).setReportFileData(deviceReportData(lib.DeviceQuery{Last: str("7d"), WithConnectionQuality: yes()}), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	raw, err := json.Marshal(got["devices"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"values":null`) {
		t.Errorf("a history came out as null: %s", raw)
	}
	if !strings.Contains(string(raw), `"values":[]`) {
		t.Errorf("the device without history has no empty list: %s", raw)
	}
}
