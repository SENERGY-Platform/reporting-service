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
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/device_repository"
	"github.com/SENERGY-Platform/reporting-service/pkg/config"
	"github.com/go-resty/resty/v2"
)

func sampleLocations() []device_repository.Location {
	return []device_repository.Location{
		{Id: "loc-a", Name: "Hall A", Description: "first", Image: "data:image/png;base64,AAAA", DeviceIds: []string{"dev-1", "dev-2"}},
		{Id: "loc-b", Name: "Hall B", Image: "data:image/png;base64,BBBB", DeviceIds: []string{"dev-2", "dev-3"}},
		{Id: "loc-c", Name: "Empty hall"},
		{Id: "loc-d", Name: "Grouped hall", DeviceGroupIds: []string{"group-1"}},
	}
}

func TestBuildLocationResultAssignsADeviceOfTwoLocationsToTheFirst(t *testing.T) {
	got := buildLocationResult(sampleLocations(), true)
	if ref := got.LocationByDevice["dev-2"]; ref.Id != "loc-a" || ref.Name != "Hall A" {
		t.Errorf("dev-2 = %+v, want the first location in api order", ref)
	}
	if ref := got.LocationByDevice["dev-3"]; ref.Id != "loc-b" {
		t.Errorf("dev-3 = %+v", ref)
	}
	if len(got.LocationByDevice) != 3 {
		t.Errorf("locationByDevice = %v", got.LocationByDevice)
	}
}

func TestBuildLocationResultKeepsALocationWithoutDevices(t *testing.T) {
	got := buildLocationResult(sampleLocations(), true)
	if len(got.Locations) != 4 || got.Locations[2].Id != "loc-c" {
		t.Fatalf("locations = %+v", got.Locations)
	}
	if got.Locations[2].DeviceIds == nil || got.Locations[2].DeviceGroupIds == nil {
		t.Errorf("empty id lists must be empty arrays, not null: %+v", got.Locations[2])
	}
}

func TestBuildLocationResultDoesNotResolveDeviceGroups(t *testing.T) {
	got := buildLocationResult(sampleLocations(), true)
	if len(got.Locations[3].DeviceGroupIds) != 1 || got.Locations[3].DeviceGroupIds[0] != "group-1" {
		t.Errorf("group ids must stay in locations: %+v", got.Locations[3])
	}
	for deviceId, ref := range got.LocationByDevice {
		if ref.Id == "loc-d" {
			t.Errorf("%s was assigned to a location that only has a group", deviceId)
		}
	}
}

func TestBuildLocationResultWithoutImageClearsOnlyTheImage(t *testing.T) {
	with := buildLocationResult(sampleLocations(), true)
	without := buildLocationResult(sampleLocations(), false)
	for i := range with.Locations {
		if without.Locations[i].Image != "" {
			t.Errorf("image of %s was kept", without.Locations[i].Id)
		}
		want := with.Locations[i]
		want.Image = ""
		if !reflect.DeepEqual(without.Locations[i], want) {
			t.Errorf("location %d changed beyond the image: %+v", i, without.Locations[i])
		}
	}
	if !reflect.DeepEqual(with.LocationByDevice, without.LocationByDevice) {
		t.Errorf("locationByDevice differs")
	}
	if with.Locations[0].Image != "data:image/png;base64,AAAA" {
		t.Errorf("image was lost with withImage true")
	}
}

func locationClient(t *testing.T, body string) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/device-repository/locations" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Total-Count", "1")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Client{DeviceRepository: &device_repository.Client{BaseUrl: srv.URL, HttpClient: resty.New()}}
}

const oneLocation = `[{"id":"loc-a","name":"Hall A","description":"","image":"data:x","device_ids":["dev-1"],"device_group_ids":[]}]`

func locationReportData(query lib.LocationQuery) map[string]lib.ReportObject {
	return map[string]lib.ReportObject{
		"plan": {DataType: lib.DataType{Name: "plan", ValueType: "object"}, LocationQuery: &query},
	}
}

func TestSetReportFileDataResolvesALocationQuery(t *testing.T) {
	client := locationClient(t, oneLocation)
	got, err := client.setReportFileData(locationReportData(lib.LocationQuery{}), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result, ok := got["plan"].(lib.LocationResult)
	if !ok || len(result.Locations) != 1 || result.Locations[0].Image != "data:x" || result.LocationByDevice["dev-1"].Id != "loc-a" {
		t.Errorf("plan = %#v", got["plan"])
	}
}

func TestSetReportFileDataLocationQueryWithImageFalse(t *testing.T) {
	client := locationClient(t, oneLocation)
	off := false
	got, err := client.setReportFileData(locationReportData(lib.LocationQuery{WithImage: &off}), testToken(t, "user-1"), "report-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := got["plan"].(lib.LocationResult)
	if result.Locations[0].Image != "" || result.Locations[0].Name != "Hall A" {
		t.Errorf("plan = %#v", result)
	}
}

func TestSetReportFileDataNamesTheObjectOfAFailedLocationQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	client := &Client{DeviceRepository: &device_repository.Client{BaseUrl: srv.URL, HttpClient: resty.New()}}
	_, err := client.setReportFileData(locationReportData(lib.LocationQuery{}), testToken(t, "user-1"), "report-1")
	if err == nil || !strings.Contains(err.Error(), "report object plan") || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v", err)
	}
}

func TestLocationQueryDoesNotNeedFiguresUrl(t *testing.T) {
	client := NewClient(nil, &config.Config{}, newPermissionsStub())
	if client.DeviceRepository == nil {
		t.Fatal("the device repository client is missing without FIGURES_URL")
	}
	if client.Figures != nil {
		t.Error("figures must stay off without FIGURES_URL")
	}
}
