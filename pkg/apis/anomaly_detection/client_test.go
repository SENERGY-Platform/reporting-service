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

package anomaly_detection

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func fake(n int) []Anomaly {
	list := make([]Anomaly, n)
	for i := range list {
		// newest first, like the service
		list[i] = Anomaly{Handler: "standstill", Device: "dev-" + strconv.Itoa(i%3), UnixTimestamp: int64(2000000 - i)}
	}
	return list
}

type paged struct {
	all      []Anomaly
	total    any // nil leaves the field out
	requests []map[string]string
}

func (p *paged) server(t *testing.T) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anomalies" || r.Header.Get("Authorization") != "Bearer t" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		q := map[string]string{}
		for k := range r.URL.Query() {
			q[k] = r.URL.Query().Get(k)
		}
		p.requests = append(p.requests, q)
		limit, _ := strconv.Atoi(q["limit"])
		offset, _ := strconv.Atoi(q["offset"])
		items := []Anomaly{}
		if offset < len(p.all) {
			items = p.all[offset:min(offset+limit, len(p.all))]
		}
		body := map[string]any{"anomalies": items}
		if p.total != nil {
			body["total"] = p.total
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL+"/", time.Second)
}

var from, to = time.Unix(1000, 0), time.Unix(2000, 0)

func TestListReadsTwoFullPagesAndARest(t *testing.T) {
	p := &paged{all: fake(2500), total: 2500}
	got, truncated, err := p.server(t).List("Bearer t", []string{"a", "b"}, from, to)
	if err != nil || truncated || len(got) != 2500 {
		t.Fatalf("len = %d, truncated = %v, err = %v", len(got), truncated, err)
	}
	if len(p.requests) != 3 {
		t.Fatalf("requests = %d, want 3 (no extra call once the total is reached)", len(p.requests))
	}
	first := p.requests[0]
	if first["from"] != "1000" || first["to"] != "2000" || first["handlers"] != "a,b" || first["limit"] != "1000" || first["offset"] != "0" {
		t.Errorf("first request = %v", first)
	}
	if p.requests[2]["offset"] != "2000" {
		t.Errorf("third request = %v", p.requests[2])
	}
	if got[0].UnixTimestamp < got[2499].UnixTimestamp {
		t.Errorf("order was not kept")
	}
}

func TestListWithoutAHandlerFilterSendsNoHandlers(t *testing.T) {
	p := &paged{all: fake(1), total: 1}
	if _, _, err := p.server(t).List("Bearer t", nil, from, to); err != nil {
		t.Fatal(err)
	}
	if _, set := p.requests[0]["handlers"]; set {
		t.Errorf("handlers = %v", p.requests[0])
	}
}

func TestListWithoutATotalReadsUntilAnEmptyPage(t *testing.T) {
	p := &paged{all: fake(1500)}
	got, truncated, err := p.server(t).List("Bearer t", nil, from, to)
	if err != nil || truncated || len(got) != 1500 || len(p.requests) != 3 {
		t.Fatalf("len = %d, truncated = %v, requests = %d, err = %v", len(got), truncated, len(p.requests), err)
	}
}

func TestListStopsAtAnEmptyPageWhenTheTotalIsTooLarge(t *testing.T) {
	p := &paged{all: fake(1200), total: 99999}
	got, truncated, err := p.server(t).List("Bearer t", nil, from, to)
	if err != nil || truncated || len(got) != 1200 || len(p.requests) != 3 {
		t.Fatalf("len = %d, truncated = %v, requests = %d, err = %v", len(got), truncated, len(p.requests), err)
	}
}

func TestListStopsAtTheTotalEvenWhenMoreComes(t *testing.T) {
	p := &paged{all: fake(3000), total: 1000}
	got, _, err := p.server(t).List("Bearer t", nil, from, to)
	if err != nil || len(got) != 1000 || len(p.requests) != 1 {
		t.Fatalf("len = %d, requests = %d, err = %v", len(got), len(p.requests), err)
	}
}

func TestListSetsTruncatedAtTheCap(t *testing.T) {
	p := &paged{all: fake(7000), total: 7000}
	got, truncated, err := p.server(t).List("Bearer t", nil, from, to)
	if err != nil || !truncated || len(got) != MaxAnomalies || len(p.requests) != 5 {
		t.Fatalf("len = %d, truncated = %v, requests = %d, err = %v", len(got), truncated, len(p.requests), err)
	}
	if got[0].UnixTimestamp != 2000000 {
		t.Errorf("the newest entries must be kept")
	}
}

func TestListWithExactlyTheCapIsNotTruncated(t *testing.T) {
	p := &paged{all: fake(MaxAnomalies), total: MaxAnomalies}
	got, truncated, err := p.server(t).List("Bearer t", nil, from, to)
	if err != nil || truncated || len(got) != MaxAnomalies {
		t.Fatalf("len = %d, truncated = %v, err = %v", len(got), truncated, err)
	}
}

func TestListAtTheCapWithoutATotalMayBeTruncated(t *testing.T) {
	p := &paged{all: fake(MaxAnomalies)}
	_, truncated, err := p.server(t).List("Bearer t", nil, from, to)
	if err != nil || !truncated {
		t.Fatalf("truncated = %v, err = %v: a cap hit with unknown total must say so", truncated, err)
	}
}

func TestListTrimsAServerThatIgnoresTheLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"total": 9000, "anomalies": fake(6000)})
	}))
	defer srv.Close()
	got, truncated, err := NewClient(srv.URL, time.Second).List("Bearer t", nil, from, to)
	if err != nil || !truncated || len(got) != MaxAnomalies {
		t.Fatalf("len = %d, truncated = %v, err = %v", len(got), truncated, err)
	}
}

func TestListReturnsTheStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("nope"))
	}))
	defer srv.Close()
	_, _, err := NewClient(srv.URL, time.Second).List("Bearer t", nil, from, to)
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != 403 {
		t.Errorf("err = %v", err)
	}
}
