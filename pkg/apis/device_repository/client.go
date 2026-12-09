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
	"fmt"
	"github.com/SENERGY-Platform/reporting-service/pkg/util"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
)

// StatusError is a non-200 answer of the device repository.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("device_repository.client - response code %d: %s", e.Status, e.Body)
}

type Client struct {
	Url        string
	Port       int64
	BaseUrl    string
	HttpClient *resty.Client
}

func NewClient(url string, port int64, timeout time.Duration) *Client {
	client := resty.New().SetTimeout(timeout)
	return &Client{Url: url, Port: port, BaseUrl: fmt.Sprintf("%v:%v", url, port), HttpClient: client}
}

type Attribute struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type GraphNode struct {
	Id string `json:"id"`
	// ResourceType is device, dashboard-custom, thing or empty for group nodes.
	ResourceType string      `json:"resource_type"`
	ResourceId   string      `json:"resource_id"`
	Attributes   []Attribute `json:"attributes"`
}

// GraphEdge points from the child to its parent. A weight of zero means detached,
// an absent weight is an edge whose share is not known.
type GraphEdge struct {
	FromNodeId string   `json:"from_node_id"`
	ToNodeId   string   `json:"to_node_id"`
	Weight     *float64 `json:"weight"`
}

type Graph struct {
	Id         string      `json:"id"`
	Attributes []Attribute `json:"attributes"`
	Nodes      []GraphNode `json:"nodes"`
	Edges      []GraphEdge `json:"edges"`
}

// GetGraph returns a unit graph the token may read.
func (c *Client) GetGraph(authTokenString string, id string) (graph Graph, err error) {
	response, err := c.HttpClient.R().
		SetHeader("Authorization", authTokenString).
		Get(c.BaseUrl + "/device-repository/graphs/" + url.PathEscape(id))
	if err != nil {
		return
	}
	if response.StatusCode() != http.StatusOK {
		return graph, &StatusError{Status: response.StatusCode(), Body: util.ShortUpstreamBody(response.String())}
	}
	if err = json.Unmarshal(response.Body(), &graph); err != nil {
		return graph, fmt.Errorf("device_repository.client - response unmarshal error: %w", err)
	}
	return
}

const deviceTypeChunk = 50

// GetDeviceTypeNames reads the device type name of each device it can read, keyed by
// device id. A device the token may not read, or whose type has no name, is absent.
func (c *Client) GetDeviceTypeNames(authTokenString string, deviceIds []string) (map[string]string, error) {
	names := map[string]string{}
	for start := 0; start < len(deviceIds); start += deviceTypeChunk {
		chunk := deviceIds[start:min(start+deviceTypeChunk, len(deviceIds))]
		escaped := make([]string, len(chunk))
		for i, id := range chunk {
			escaped[i] = url.QueryEscape(id)
		}
		response, err := c.HttpClient.R().
			SetHeader("Authorization", authTokenString).
			Get(c.BaseUrl + "/device-repository/extended-devices?fulldt=false&ids=" + strings.Join(escaped, ","))
		if err != nil {
			return nil, err
		}
		if response.StatusCode() != http.StatusOK {
			return nil, &StatusError{Status: response.StatusCode(), Body: util.ShortUpstreamBody(response.String())}
		}
		var devices []struct {
			Id             string `json:"id"`
			DeviceTypeName string `json:"device_type_name"`
		}
		if err = json.Unmarshal(response.Body(), &devices); err != nil {
			return nil, fmt.Errorf("device_repository.client - response unmarshal error: %w", err)
		}
		for _, device := range devices {
			if device.Id != "" && device.DeviceTypeName != "" {
				names[device.Id] = device.DeviceTypeName
			}
		}
	}
	return names, nil
}

// Location is a place of the user with its devices and device groups. Image is a
// data url set in the web ui, empty as long as none was set.
type Location struct {
	Id             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Image          string   `json:"image"`
	DeviceIds      []string `json:"device_ids"`
	DeviceGroupIds []string `json:"device_group_ids"`
}

const (
	locationPageSize = 100
	// maxLocations bounds the loop against a backend that answers every offset with the same
	// page. The count of X-Total-Count and the empty page both depend on the other side
	// behaving, and a job worker that spins forever reports nothing at all.
	maxLocations = 10000
)

// ListLocations reads every location the token may read, in the order of the api
// (name ascending). It stops at the count of X-Total-Count, at an empty page or at
// maxLocations, so neither a missing header nor an ignored offset can make it loop.
func (c *Client) ListLocations(authTokenString string) ([]Location, error) {
	locations := []Location{}
	for {
		response, err := c.HttpClient.R().
			SetHeader("Authorization", authTokenString).
			SetQueryParam("limit", strconv.Itoa(locationPageSize)).
			SetQueryParam("offset", strconv.Itoa(len(locations))).
			SetQueryParam("sort", "name.asc").
			Get(c.BaseUrl + "/device-repository/locations")
		if err != nil {
			return nil, err
		}
		if response.StatusCode() != http.StatusOK {
			return nil, &StatusError{Status: response.StatusCode(), Body: util.ShortUpstreamBody(response.String())}
		}
		var page []Location
		if err = json.Unmarshal(response.Body(), &page); err != nil {
			return nil, fmt.Errorf("device_repository.client - response unmarshal error: %w", err)
		}
		if len(page) == 0 {
			return locations, nil
		}
		locations = append(locations, page...)
		if total, convErr := strconv.Atoi(response.Header().Get("X-Total-Count")); convErr == nil && len(locations) >= total {
			return locations, nil
		}
		if len(locations) >= maxLocations {
			return nil, fmt.Errorf("device_repository.client - more than %v locations, the service does not seem to page", maxLocations)
		}
	}
}

// ThingKindMeter is the kind of a thing that stands for a metering point. An empty kind
// is a consumer.
const ThingKindMeter = "meter"

// ThingReading is the counter reading of a link at installation and, once the link has
// ended, at removal.
type ThingReading struct {
	ServiceId  string   `json:"service_id"`
	Column     string   `json:"column"`
	FromValue  float64  `json:"from_value"`
	UntilValue *float64 `json:"until_value,omitempty"`
}

// ThingDeviceLink is a period in which a device measured a thing, half-open [From, Until).
// Until is nil while the link is open. Times stay as the device repository wrote them.
type ThingDeviceLink struct {
	Id       string         `json:"id"`
	DeviceId string         `json:"device_id"`
	From     string         `json:"from"`
	Until    *string        `json:"until"`
	Readings []ThingReading `json:"readings,omitempty"`
	Factor   *float64       `json:"factor,omitempty"`
}

type Thing struct {
	Id          string            `json:"id"`
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	DeviceLinks []ThingDeviceLink `json:"device_links"`
}

const (
	thingPageSize = 100
	// maxThings bounds the loop for the same reason as maxLocations.
	maxThings = 10000
)

// ListThings reads every thing of the given kind the token may read, in the order of the
// api (id ascending). The api has no filter for the kind, so the pages are read whole and
// filtered here, and the offset counts what was read, not what was kept. An empty kind
// keeps all things, ThingKindMeter keeps the meters.
func (c *Client) ListThings(authTokenString string, kind string) ([]Thing, error) {
	things := []Thing{}
	read := 0
	for {
		response, err := c.HttpClient.R().
			SetHeader("Authorization", authTokenString).
			SetQueryParam("limit", strconv.Itoa(thingPageSize)).
			SetQueryParam("offset", strconv.Itoa(read)).
			SetQueryParam("sort", "id.asc").
			Get(c.BaseUrl + "/device-repository/things")
		if err != nil {
			return nil, err
		}
		if response.StatusCode() != http.StatusOK {
			return nil, &StatusError{Status: response.StatusCode(), Body: util.ShortUpstreamBody(response.String())}
		}
		var page []Thing
		if err = json.Unmarshal(response.Body(), &page); err != nil {
			return nil, fmt.Errorf("device_repository.client - response unmarshal error: %w", err)
		}
		if len(page) == 0 {
			return things, nil
		}
		read += len(page)
		for _, thing := range page {
			if kind == "" || thing.Kind == kind {
				if thing.DeviceLinks == nil {
					thing.DeviceLinks = []ThingDeviceLink{}
				}
				things = append(things, thing)
			}
		}
		if total, convErr := strconv.Atoi(response.Header().Get("X-Total-Count")); convErr == nil && read >= total {
			return things, nil
		}
		if read >= maxThings {
			return nil, fmt.Errorf("device_repository.client - more than %v things, the service does not seem to page", maxThings)
		}
	}
}
