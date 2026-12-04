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
	"time"

	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/anomaly_detection"
	"github.com/SENERGY-Platform/reporting-service/pkg/config"
)

func anomalyReportData(query lib.AnomalyQuery) map[string]lib.ReportObject {
	return map[string]lib.ReportObject{
		"anomalies": {DataType: lib.DataType{Name: "anomalies", ValueType: "object"}, AnomalyQuery: &query},
	}
}

const anomalyBody = `{"total": 3, "anomalies": [
  {"handler": "standstill", "device": "dev-1", "service": "svc", "description": "newest", "unix_timestamp": 300},
  {"handler": "standstill", "device": "dev-2", "service": "svc", "description": "other", "unix_timestamp": 250},
  {"handler": "leak", "device": "dev-1", "service": "svc", "description": "older", "unix_timestamp": 100}]}`

func anomalyClient(t *testing.T, requests *[]string) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests != nil {
			*requests = append(*requests, r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(anomalyBody))
	}))
	t.Cleanup(srv.Close)
	return &Client{
		Anomalies: anomaly_detection.NewClient(srv.URL, time.Second),
		now:       func() time.Time { return time.Unix(10000, 0) },
	}
}

func TestAnomalyQueryIndexesByDeviceNewestFirst(t *testing.T) {
	var requests []string
	got, err := anomalyClient(t, &requests).setReportFileData(anomalyReportData(lib.AnomalyQuery{Last: str("1h"), Handlers: []string{"standstill", "leak"}}), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result, ok := got["anomalies"].(lib.AnomalyResult)
	if !ok || len(result.Anomalies) != 3 || result.Truncated {
		t.Fatalf("anomalies = %#v", got["anomalies"])
	}
	dev1 := result.ByDevice["dev-1"]
	if len(dev1) != 2 || dev1[0].UnixTimestamp != 300 || dev1[1].UnixTimestamp != 100 {
		t.Errorf("dev-1 = %+v, want newest first", dev1)
	}
	if _, present := result.ByDevice["dev-3"]; present || len(result.ByDevice) != 2 {
		t.Errorf("byDevice = %v, a device without anomaly must be absent", result.ByDevice)
	}
	if len(requests) != 1 || !strings.Contains(requests[0], "from=6400") || !strings.Contains(requests[0], "to=10000") || !strings.Contains(requests[0], "handlers=standstill%2Cleak") {
		t.Errorf("requests = %v", requests)
	}
	raw, _ := json.Marshal(result)
	if !strings.Contains(string(raw), `"unix_timestamp":300`) || !strings.Contains(string(raw), `"byDevice"`) || !strings.Contains(string(raw), `"truncated":false`) {
		t.Errorf("json = %s", raw)
	}
}

func TestAnomalyQueryWithoutLastFails(t *testing.T) {
	client := anomalyClient(t, nil)
	for name, last := range map[string]*string{"missing": nil, "empty": str("")} {
		_, err := client.setReportFileData(anomalyReportData(lib.AnomalyQuery{Last: last}), testToken(t, "user-1"), "report-1")
		if err == nil || !strings.Contains(err.Error(), "report object anomalies") || !strings.Contains(err.Error(), "needs last") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	_, err := client.setReportFileData(anomalyReportData(lib.AnomalyQuery{Last: str("soon")}), testToken(t, "user-1"), "report-1")
	if err == nil {
		t.Error("an unparsable last must fail")
	}
}

func TestAnomalyQueryWithoutUrlFailsOnlyWithAnAnomalyQuery(t *testing.T) {
	client := NewClient(nil, &config.Config{}, newPermissionsStub())
	if client.Anomalies != nil {
		t.Fatal("the anomaly client must be off without ANOMALY_DETECTION_URL")
	}
	_, err := client.setReportFileData(anomalyReportData(lib.AnomalyQuery{Last: str("7d")}), testToken(t, "user-1"), "report-1")
	if err == nil || !strings.Contains(err.Error(), "ANOMALY_DETECTION_URL") {
		t.Errorf("err = %v", err)
	}
	plain := map[string]lib.ReportObject{"x": {DataType: lib.DataType{Name: "x", ValueType: "string"}, Value: "v"}}
	got, err := client.setReportFileData(plain, testToken(t, "user-1"), "report-1")
	if err != nil || got["x"] != "v" {
		t.Errorf("a report without anomalyQuery must run: %v, %v", got, err)
	}
	withUrl := NewClient(nil, &config.Config{AnomalyDetection: config.AnomalyDetectionConfig{Url: "http://gateway/anomaly-detection"}}, newPermissionsStub())
	if withUrl.Anomalies == nil {
		t.Error("the anomaly client is missing although the url is set")
	}
}

func TestAnomalyQueryTruncatedReachesTheResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"total": 99999, "anomalies": [` + strings.Repeat(`{"handler":"h","device":"dev-1","unix_timestamp":1},`, 999) + `{"handler":"h","device":"dev-1","unix_timestamp":1}]}`))
	}))
	defer srv.Close()
	client := &Client{Anomalies: anomaly_detection.NewClient(srv.URL, time.Second), now: time.Now}
	got, err := client.setReportFileData(anomalyReportData(lib.AnomalyQuery{Last: str("7d")}), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatal(err)
	}
	result := got["anomalies"].(lib.AnomalyResult)
	if !result.Truncated || len(result.Anomalies) != anomaly_detection.MaxAnomalies {
		t.Errorf("truncated = %v, len = %d", result.Truncated, len(result.Anomalies))
	}
}

func TestAnomalyQueryFailureNamesTheObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer srv.Close()
	client := &Client{Anomalies: anomaly_detection.NewClient(srv.URL, time.Second)}
	_, err := client.setReportFileData(anomalyReportData(lib.AnomalyQuery{Last: str("7d")}), testToken(t, "user-1"), "report-1")
	if err == nil || !strings.Contains(err.Error(), "report object anomalies") || !strings.Contains(err.Error(), "502") {
		t.Errorf("err = %v", err)
	}
}

// A handler of nothing but spaces reaches the service as an empty parameter, and an empty
// parameter there means every handler, so the filter would vanish without a word.
//
// The error has to be the one about handlers. A client that reaches a working service would
// otherwise fail further down for an unrelated reason and the test would pass either way.
func TestAnomalyQueryRejectsAHandlerOfSpaces(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"total":0,"anomalies":[]}`))
	}))
	defer srv.Close()
	client := &Client{Anomalies: anomaly_detection.NewClient(srv.URL, time.Second), now: time.Now}
	for _, handler := range []string{" ", "\t", "  \n "} {
		_, err := client.anomalyData("token", lib.AnomalyQuery{Last: str("7d"), Handlers: []string{handler}})
		if err == nil || !strings.Contains(err.Error(), "handlers") {
			t.Errorf("handler %q gave err = %v", handler, err)
		}
	}
}
