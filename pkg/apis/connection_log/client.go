/*
 * Copyright 2025 InfAI (CC SES)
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

package connection_log

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/SENERGY-Platform/reporting-service/pkg/util"
	"net/http"
	"time"

	connectionLogModels "github.com/SENERGY-Platform/connection-log/pkg/model"
	"github.com/go-resty/resty/v2"
)

type Client struct {
	Url        string
	Port       int64
	BaseUrl    string
	HttpClient *resty.Client
}

func NewClient(url string, port int64) *Client {
	client := resty.New()
	return &Client{Url: url, Port: port, BaseUrl: fmt.Sprintf("%v:%v", url, port), HttpClient: client}
}

func (s *Client) Query(authTokenString string, ids []string, duration time.Duration) (data []connectionLogModels.ResourceHistoricalStates, err error) {
	dur := connectionLogModels.Duration(duration)
	response, err := s.HttpClient.R().
		SetHeader("Authorization", authTokenString).
		SetBody(connectionLogModels.QueryHistorical{QueryBase: connectionLogModels.QueryBase{IDs: ids}, Range: dur}).
		Post(s.BaseUrl + "/connection-log/historical/query/list")
	if err != nil {
		return
	}
	if response.StatusCode() != http.StatusOK {
		return data, errors.New("connection_log.client - response code error: " + response.String())
	}
	err = json.Unmarshal(response.Body(), &data)
	return
}

// QualityThresholds are the limits the service judged with, reported once per answer.
type QualityThresholds struct {
	FlapMaxChanges    int     `json:"flap_max_changes"`
	FlapWindowSeconds int     `json:"flap_window_seconds"`
	WorkHoursStart    int     `json:"work_hours_start"`
	WorkHoursEnd      int     `json:"work_hours_end"`
	DaytimeShare      float64 `json:"daytime_share"`
	DaytimeMinOutages int     `json:"daytime_min_outages"`
}

// DeviceQuality is the verdict of the service for one device. A device without a
// history is present with NoData true.
type DeviceQuality struct {
	Id                         string     `json:"id"`
	NoData                     bool       `json:"no_data"`
	Changes                    int        `json:"changes"`
	LastChange                 *time.Time `json:"last_change"`
	ConnectedAtEnd             *bool      `json:"connected_at_end"`
	Flapping                   bool       `json:"flapping"`
	FlappingMaxChangesInWindow int        `json:"flapping_max_changes_in_window"`
	DaytimeOnly                bool       `json:"daytime_only"`
	DaytimeShare               float64    `json:"daytime_share"`
	Outages                    int        `json:"outages"`
	DaytimeOutages             int        `json:"daytime_outages"`
}

// ConnectionQuality is the answer of the connection quality route.
type ConnectionQuality struct {
	Since      time.Time         `json:"since"`
	Until      time.Time         `json:"until"`
	Timezone   string            `json:"timezone"`
	Thresholds QualityThresholds `json:"thresholds"`
	Devices    []DeviceQuality   `json:"devices"`
}

// Quality asks for the connection quality of the devices in [since, until).
func (s *Client) Quality(authTokenString string, ids []string, since time.Time, until time.Time) (data ConnectionQuality, err error) {
	response, err := s.HttpClient.R().
		SetHeader("Authorization", authTokenString).
		SetBody(map[string]any{"ids": ids, "since": since.UTC().Format(time.RFC3339), "until": until.UTC().Format(time.RFC3339)}).
		Post(s.BaseUrl + "/connection-log/historical/query/connection-quality")
	if err != nil {
		return
	}
	if response.StatusCode() != http.StatusOK {
		return data, errors.New("connection_log.client - connection quality response code error: " + util.ShortUpstreamBody(response.String()))
	}
	if err = json.Unmarshal(response.Body(), &data); err != nil {
		return data, fmt.Errorf("connection_log.client - connection quality response unmarshal error: %w", err)
	}
	return
}
