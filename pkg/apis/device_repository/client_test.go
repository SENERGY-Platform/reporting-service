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
package device_repository

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-resty/resty/v2"
)

func testClient(url string) *Client {
	return &Client{BaseUrl: url, HttpClient: resty.New()}
}

func fakeLocations(n int) []Location {
	list := make([]Location, n)
	for i := range list {
		list[i] = Location{Id: fmt.Sprintf("loc-%03d", i), Name: fmt.Sprintf("Hall %03d", i), DeviceIds: []string{fmt.Sprintf("dev-%03d", i)}}
	}
	return list
}

// pagedServer serves all like the device repository: limit and offset, and the total
// in X-Total-Count unless header is "-" (absent) or another fixed value.
func pagedServer(t *testing.T, all []Location, header string, requests *int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests++
		if r.URL.Path != "/device-repository/locations" || r.Header.Get("Authorization") != "Bearer t" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		end := min(offset+limit, len(all))
		page := []Location{}
		if offset < len(all) {
			page = all[offset:end]
		}
		switch header {
		case "":
			w.Header().Set("X-Total-Count", strconv.Itoa(len(all)))
		case "-":
		default:
			w.Header().Set("X-Total-Count", header)
		}
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListLocationsReadsEveryPage(t *testing.T) {
	all := fakeLocations(250)
	requests := 0
	got, err := testClient(pagedServer(t, all, "", &requests).URL).ListLocations("Bearer t")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 250 || got[0].Id != "loc-000" || got[249].Id != "loc-249" {
		t.Fatalf("got %d locations, first %v", len(got), got[0])
	}
	if requests != 3 {
		t.Errorf("requests = %d, want 3 because the total ends the loop after the rest page", requests)
	}
}

func TestListLocationsWithAFullLastPageStopsAtTheTotal(t *testing.T) {
	requests := 0
	got, err := testClient(pagedServer(t, fakeLocations(200), "", &requests).URL).ListLocations("Bearer t")
	if err != nil || len(got) != 200 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
	if requests != 2 {
		t.Errorf("requests = %d, want 2, a third would read one page too many", requests)
	}
}

func TestListLocationsEndsWithoutTheTotalHeader(t *testing.T) {
	requests := 0
	got, err := testClient(pagedServer(t, fakeLocations(150), "-", &requests).URL).ListLocations("Bearer t")
	if err != nil || len(got) != 150 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
	if requests != 3 {
		t.Errorf("requests = %d, want 3 with the empty page as the end", requests)
	}
}

func TestListLocationsEndsWithAnUnparsableTotalHeader(t *testing.T) {
	requests := 0
	got, err := testClient(pagedServer(t, fakeLocations(120), "many", &requests).URL).ListLocations("Bearer t")
	if err != nil || len(got) != 120 || requests != 3 {
		t.Fatalf("got %d, requests %d, err %v", len(got), requests, err)
	}
}

func TestListLocationsEndsWhenTheTotalNamesMoreThanEverComes(t *testing.T) {
	requests := 0
	got, err := testClient(pagedServer(t, fakeLocations(130), "5000", &requests).URL).ListLocations("Bearer t")
	if err != nil || len(got) != 130 || requests != 3 {
		t.Fatalf("got %d, requests %d, err %v", len(got), requests, err)
	}
}

func TestListLocationsOfNoneIsAnEmptyList(t *testing.T) {
	requests := 0
	got, err := testClient(pagedServer(t, nil, "", &requests).URL).ListLocations("Bearer t")
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %#v, err %v", got, err)
	}
}

func TestListLocationsReadsTheFieldsAndAnEmptyImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Total-Count", "1")
		_, _ = w.Write([]byte(`[{"id":"l1","name":"Hall","description":"d","image":"","device_ids":["d1","d2"],"device_group_ids":["g1"]}]`))
	}))
	defer srv.Close()
	got, err := testClient(srv.URL).ListLocations("Bearer t")
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, err %v", got, err)
	}
	l := got[0]
	if l.Id != "l1" || l.Name != "Hall" || l.Description != "d" || l.Image != "" || len(l.DeviceIds) != 2 || l.DeviceIds[1] != "d2" || len(l.DeviceGroupIds) != 1 || l.DeviceGroupIds[0] != "g1" {
		t.Errorf("location = %+v", l)
	}
}

func TestListLocationsTurnsARefusalIntoAStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("forbidden"))
	}))
	defer srv.Close()
	_, err := testClient(srv.URL).ListLocations("Bearer t")
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != 403 || statusErr.Body != "forbidden" {
		t.Errorf("err = %v", err)
	}
}

func TestListLocationsNamesAnUnreadableAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not json"))
	}))
	defer srv.Close()
	_, err := testClient(srv.URL).ListLocations("Bearer t")
	if err == nil || !strings.HasPrefix(err.Error(), "device_repository.client - response unmarshal error") {
		t.Errorf("err = %v", err)
	}
}

// A backend that answers every offset with the same page keeps the loop going: neither the
// header nor the empty page ever arrives, and a job worker spinning forever reports nothing.
func TestListLocationsStopsWhenTheServiceIgnoresTheOffset(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		page := make([]Location, 0, locationPageSize)
		for i := 0; i < locationPageSize; i++ {
			page = append(page, Location{Id: fmt.Sprintf("loc-%03d", i)})
		}
		_ = json.NewEncoder(w).Encode(page)
	}))
	defer server.Close()
	_, err := (&Client{BaseUrl: server.URL, HttpClient: resty.New()}).ListLocations("token")
	if err == nil {
		t.Fatal("expected an error, got none")
	}
	if want := maxLocations/locationPageSize + 1; calls > want {
		t.Errorf("the service was asked %d times, want at most %d", calls, want)
	}
}

// An error travels into a log at ERROR level, which notifies, and into the stored error of a
// report job, which its owner reads. A full foreign answer puts a kilobyte of HTML in both.
func TestListLocationsShortensTheUpstreamBody(t *testing.T) {
	body := strings.Repeat("x", 5000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	_, err := (&Client{BaseUrl: server.URL, HttpClient: resty.New()}).ListLocations("token")
	if err == nil {
		t.Fatal("expected an error, got none")
	}
	if len([]rune(err.Error())) > 500 {
		t.Errorf("the error is %d runes long", len([]rune(err.Error())))
	}
}

func fakeThings(n int) []Thing {
	list := make([]Thing, n)
	for i := range list {
		list[i] = Thing{Id: fmt.Sprintf("thing-%03d", i), Name: fmt.Sprintf("Meter %03d", i)}
		if i%2 == 0 {
			list[i].Kind = ThingKindMeter
		}
	}
	return list
}

func thingServer(t *testing.T, all []Thing, requests *int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests++
		if r.URL.Path != "/device-repository/things" || r.Header.Get("Authorization") != "Bearer t" || r.URL.Query().Get("sort") != "id.asc" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		page := []Thing{}
		if offset < len(all) {
			page = all[offset:min(offset+limit, len(all))]
		}
		w.Header().Set("X-Total-Count", strconv.Itoa(len(all)))
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListThingsPagesOverAllThingsAndKeepsTheMeters(t *testing.T) {
	requests := 0
	got, err := testClient(thingServer(t, fakeThings(250), &requests).URL).ListThings("Bearer t", ThingKindMeter)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 125 || got[0].Id != "thing-000" || got[124].Id != "thing-248" {
		t.Fatalf("got %d meters", len(got))
	}
	if requests != 3 {
		t.Errorf("requests = %d, want 3 because the offset counts what was read, not what was kept", requests)
	}
}

func TestListThingsWithoutAKindKeepsAll(t *testing.T) {
	requests := 0
	got, err := testClient(thingServer(t, fakeThings(150), &requests).URL).ListThings("Bearer t", "")
	if err != nil || len(got) != 150 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
}

func TestListThingsKeepsTheLinksAsStored(t *testing.T) {
	body := `[{"id":"t1","name":"M","kind":"meter","device_links":[{"id":"l1","device_id":"d1","from":"2026-01-01T00:00:00Z","until":"2026-02-01T00:00:00Z","readings":[{"service_id":"s","column":"c","from_value":1,"until_value":99.5}],"factor":40},{"id":"l2","device_id":"d1","from":"2026-02-01T00:00:00Z","until":null}]}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Total-Count", "1")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	got, err := testClient(srv.URL).ListThings("Bearer t", ThingKindMeter)
	if err != nil || len(got) != 1 || len(got[0].DeviceLinks) != 2 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	first, second := got[0].DeviceLinks[0], got[0].DeviceLinks[1]
	if first.Until == nil || *first.Until != "2026-02-01T00:00:00Z" || *first.Readings[0].UntilValue != 99.5 || *first.Factor != 40 {
		t.Errorf("first link = %+v", first)
	}
	if second.Until != nil || second.DeviceId != "d1" {
		t.Errorf("second link = %+v", second)
	}
}

func TestListThingsReportsAnErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer srv.Close()
	_, err := testClient(srv.URL).ListThings("Bearer t", ThingKindMeter)
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != 403 {
		t.Errorf("err = %v", err)
	}
}
