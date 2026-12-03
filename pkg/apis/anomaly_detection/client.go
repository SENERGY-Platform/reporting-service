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
	"fmt"
	"github.com/SENERGY-Platform/reporting-service/pkg/util"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
)

const (
	// PageSize is the largest limit the service accepts.
	PageSize = 1000
	// MaxAnomalies bounds one read, so a long period cannot grow a report without limit.
	MaxAnomalies = 5000
)

// StatusError is a non-200 answer of the anomaly detection service.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("anomaly_detection.client - response code %d: %s", e.Status, e.Body)
}

type Client struct {
	BaseUrl    string
	HttpClient *resty.Client
}

// NewClient takes the url of the service including the gateway's path for it.
func NewClient(baseUrl string, timeout time.Duration) *Client {
	return &Client{BaseUrl: strings.TrimRight(baseUrl, "/"), HttpClient: resty.New().SetTimeout(timeout)}
}

// Anomaly is one finding, in the field names of the service.
type Anomaly struct {
	Handler       string `json:"handler"`
	Device        string `json:"device"`
	Service       string `json:"service"`
	Description   string `json:"description"`
	UnixTimestamp int64  `json:"unix_timestamp"`
}

type page struct {
	// Total is a pointer to tell an absent count from zero.
	Total     *int      `json:"total"`
	Anomalies []Anomaly `json:"anomalies"`
}

// List reads the anomalies in [from, to), newest first, page by page. It stops at the
// reported total, at an empty page, or at MaxAnomalies. truncated is true when the cap
// cut the read while more may exist, so what is returned are the newest entries.
func (c *Client) List(authTokenString string, handlers []string, from time.Time, to time.Time) (anomalies []Anomaly, truncated bool, err error) {
	anomalies = []Anomaly{}
	for {
		request := c.HttpClient.R().
			SetHeader("Authorization", authTokenString).
			SetQueryParam("from", strconv.FormatInt(from.Unix(), 10)).
			SetQueryParam("to", strconv.FormatInt(to.Unix(), 10)).
			SetQueryParam("limit", strconv.Itoa(min(PageSize, MaxAnomalies-len(anomalies)))).
			SetQueryParam("offset", strconv.Itoa(len(anomalies)))
		if len(handlers) > 0 {
			request.SetQueryParam("handlers", strings.Join(handlers, ","))
		}
		response, err := request.Get(c.BaseUrl + "/anomalies")
		if err != nil {
			return nil, false, err
		}
		if response.StatusCode() != http.StatusOK {
			return nil, false, &StatusError{Status: response.StatusCode(), Body: util.ShortUpstreamBody(response.String())}
		}
		var p page
		if err = json.Unmarshal(response.Body(), &p); err != nil {
			return nil, false, fmt.Errorf("anomaly_detection.client - response unmarshal error: %w", err)
		}
		if len(p.Anomalies) == 0 {
			return anomalies, false, nil
		}
		anomalies = append(anomalies, p.Anomalies...)
		if len(anomalies) >= MaxAnomalies {
			cut := len(anomalies) > MaxAnomalies
			anomalies = anomalies[:MaxAnomalies]
			// Exactly the cap with a total that says nothing more exists is complete.
			return anomalies, cut || p.Total == nil || *p.Total > MaxAnomalies, nil
		}
		if p.Total != nil && len(anomalies) >= *p.Total {
			return anomalies, false, nil
		}
	}
}
