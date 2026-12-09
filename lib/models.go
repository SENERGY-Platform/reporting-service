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

package lib

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	anomalyDetection "github.com/SENERGY-Platform/reporting-service/pkg/apis/anomaly_detection"
	deviceRepository "github.com/SENERGY-Platform/reporting-service/pkg/apis/device_repository"
	timescaleModels "github.com/SENERGY-Platform/timescale-wrapper/pkg/model"
)

// ErrUnauthorized reports that the report engine did not accept the token it was
// given. It lives here so a handler can recognise it without depending on which
// reporting driver produced it.
var ErrUnauthorized = errors.New("report engine rejected the token")

// ErrReportFileNotFound reports that the report does not carry the file that was
// asked for. It is its own error so a handler does not have to name a template in
// the answer to a question about a file.
var ErrReportFileNotFound = errors.New("the report has no such file")

type Template struct {
	Name string `json:"name,omitempty"`
	Id   string `json:"id,omitempty"`
	// Description says in one or two sentences what the template is for. It is stored
	// as an asset next to the template, since a jsreport template has no such field.
	Description string `json:"description,omitempty"`
	// Title is the name a reader sees. The Name stays the identifier the engine and
	// the stored reports use, so a template can be renamed for readers without
	// breaking either. It is read from an asset that only the report-sync writes.
	Title string `json:"title,omitempty"`
	Data  Data   `json:"data,omitempty"`
	Type  string `json:"type,omitempty"`
	// Helpers is the author's handlebars helpers of a template written through
	// /templates, without the fixed set the service puts in front of them.
	Helpers string `json:"helpers,omitempty"`
	// Own reports that the template lies in the template folder, so it was written
	// through this service rather than delivered with the platform. Every template is
	// a standard template while writing templates is not configured.
	Own bool `json:"own"`
	// MayAdministrate reports that the caller may delete the template and change who
	// it is shared with. A standard template is never administrable.
	MayAdministrate bool `json:"mayAdministrate"`
	// FolderShortId is the engine folder the template lies in. It only serves to tell
	// own templates from standard ones and is left out of the answer.
	FolderShortId string `json:"-"`
}

type Data struct {
	Name           string              `json:"name,omitempty"`
	Id             string              `json:"id,omitempty"`
	DataJSONString string              `json:"dataJsonString,omitempty"`
	DataStructured map[string]DataType `json:"dataStructured,omitempty"`
}
type DataType struct {
	Name      string              `json:"name,omitempty"`
	ValueType string              `json:"valueType,omitempty"`
	Length    int                 `json:"length,omitempty"`
	Fields    map[string]DataType `json:"fields,omitempty"`
	Children  map[string]DataType `json:"children,omitempty"`
}

type ReportObject struct {
	DataType
	Value         interface{}                            `json:"value,omitempty"`
	Query         *timescaleModels.QueriesRequestElement `json:"query,omitempty"`
	QueryOptions  *QueryOptions                          `json:"queryOptions,omitempty"`
	DeviceQuery   *DeviceQuery                           `json:"deviceQuery,omitempty"`
	FiguresQuery  *FiguresQuery                          `json:"figuresQuery,omitempty"`
	LocationQuery *LocationQuery                         `json:"locationQuery,omitempty"`
	AnomalyQuery  *AnomalyQuery                          `json:"anomalyQuery,omitempty"`
	ThingQuery    *ThingQuery                            `json:"thingQuery,omitempty"`
	Fields        map[string]ReportObject                `json:"fields,omitempty"`
	Children      map[string]ReportObject                `json:"children,omitempty"`
}

type QueryOptions struct {
	RollingStartDate *string `json:"rollingStartDate,omitempty"`
	RollingEndDate   *string `json:"rollingEndDate,omitempty"`
	StartOffset      *int    `json:"startOffset,omitempty"`
	EndOffset        *int    `json:"endOffset,omitempty"`
	ResultObject     *string `json:"resultObject,omitempty"`
	ResultKey        *int    `json:"resultKey,omitempty"`
	// DeviceGroupMode is aggregate (default) or per_device, used only with a deviceGroupId.
	DeviceGroupMode *string `json:"deviceGroupMode,omitempty"`
	// Aggregation is sum (default) or mean, used only in aggregate mode.
	Aggregation *string `json:"aggregation,omitempty"`
}

const (
	DeviceGroupModeAggregate = "aggregate"
	DeviceGroupModePerDevice = "per_device"

	AggregationSum  = "sum"
	AggregationMean = "mean"
)

// GroupMode returns the device group mode, defaulting to aggregate.
func (o QueryOptions) GroupMode() (string, error) {
	if o.DeviceGroupMode == nil {
		return DeviceGroupModeAggregate, nil
	}
	switch *o.DeviceGroupMode {
	case DeviceGroupModeAggregate, DeviceGroupModePerDevice:
		return *o.DeviceGroupMode, nil
	}
	return "", fmt.Errorf("unknown device group mode %q", *o.DeviceGroupMode)
}

// GroupAggregation returns how the devices of a group are combined, defaulting to sum.
func (o QueryOptions) GroupAggregation() (string, error) {
	if o.Aggregation == nil {
		return AggregationSum, nil
	}
	switch *o.Aggregation {
	case AggregationSum, AggregationMean:
		return *o.Aggregation, nil
	}
	return "", fmt.Errorf("unknown aggregation %q", *o.Aggregation)
}

// DeviceSeries is one entry of a device group query in per_device mode.
type DeviceSeries struct {
	DeviceId  string        `json:"deviceId"`
	ServiceId string        `json:"serviceId"`
	Name      string        `json:"name"`
	Values    []interface{} `json:"values"`
}

type DeviceQuery struct {
	Last *string `json:"last,omitempty"`
	// WithConnectionQuality is false by default. When true, the result is an object
	// with the devices, each with its connection quality, and the thresholds used.
	WithConnectionQuality *bool `json:"withConnectionQuality,omitempty"`
}

// AnomalyQuery asks the anomaly detection service for the anomalies of the user. The
// resolved answer replaces the report object, in the form of AnomalyResult.
type AnomalyQuery struct {
	// Last is required, for example "7d". Without a period the service answers with
	// everything it ever collected.
	Last *string `json:"last,omitempty"`
	// Handlers limits the anomalies to these handlers, empty means all.
	Handlers []string `json:"handlers,omitempty"`
}

// LocationQuery asks for the locations of the user. The resolved answer replaces the
// report object in the data handed to the template, in the form of LocationResult.
type LocationQuery struct {
	// WithImage is true by default. A plan image is a data url that can be hundreds of
	// kilobytes, so a report that only needs the device assignment sets it to false.
	WithImage *bool `json:"withImage,omitempty"`
}

// ThingQuery asks for the things of the user that stand for a metering point (kind
// meter), with their device links. It has no options yet, {} is the minimal form. The
// resolved answer replaces the report object, in the form of ThingResult.
type ThingQuery struct{}

// ThingResult is what a report object with a thingQuery turns into. The entries keep the
// field names of the device repository.
type ThingResult struct {
	// Things is in id order.
	Things []deviceRepository.Thing `json:"things"`
}

// LocationEntry is one location in a LocationResult.
type LocationEntry struct {
	Id             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Image          string   `json:"image"`
	DeviceIds      []string `json:"deviceIds"`
	DeviceGroupIds []string `json:"deviceGroupIds"`
}

// LocationRef is the location a device belongs to.
type LocationRef struct {
	Id   string `json:"id"`
	Name string `json:"name"`
}

// LocationResult is what a report object with a locationQuery turns into.
type LocationResult struct {
	Locations []LocationEntry `json:"locations"`
	// LocationByDevice maps a device id to its location, built from the device ids of
	// the locations only. A device assigned through a device group is not in it.
	LocationByDevice map[string]LocationRef `json:"locationByDevice"`
}

// AnomalyResult is what a report object with an anomalyQuery turns into. The entries
// keep the field names of the anomaly detection service.
type AnomalyResult struct {
	// Anomalies is newest first.
	Anomalies []anomalyDetection.Anomaly `json:"anomalies"`
	// ByDevice holds the anomalies of each device, newest first. A device without an
	// anomaly is not in it.
	ByDevice map[string][]anomalyDetection.Anomaly `json:"byDevice"`
	// Truncated is true when more anomalies exist than were read, the newest are kept.
	Truncated bool `json:"truncated"`
}

type Report struct {
	Id           string                  `bson:"_id" json:"id,omitempty"`
	Name         string                  `json:"name,omitempty"`
	TemplateName string                  `json:"templateName,omitempty"`
	Data         map[string]ReportObject `json:"data,omitempty"`
	TemplateId   string                  `json:"templateId,omitempty"`
	UserId       string                  `json:"userId,omitempty"`
	// MayAdministrate reports that the caller may delete the report and change who it
	// is shared with. It is answered per request and never stored.
	MayAdministrate bool         `bson:"-" json:"mayAdministrate"`
	ReportFiles     []ReportFile `json:"reportFiles,omitempty"`
	Cron            string       `json:"cron,omitempty"`
	ScheduledFor    *time.Time   `json:"-"` // internal use
	EmailReceivers  []string     `json:"emailReceivers"`
	EmailSubject    string       `json:"emailSubject,omitempty"`
	EmailText       string       `json:"emailText,omitempty"`
	EmailHTML       string       `json:"emailHTML,omitempty"`
	CreatedAt       time.Time    `json:"createdAt,omitempty"`
	UpdatedAt       time.Time    `json:"updatedAt,omitempty"`
}

type ReportFile struct {
	Id        string    `json:"id,omitempty"`
	Link      string    `json:"-"`
	Type      string    `json:"type,omitempty"`
	CreatedAt time.Time `json:"createdAt,omitempty"`
}

type ReportJobStatus string

const (
	ReportJobPending ReportJobStatus = "pending"
	ReportJobRunning ReportJobStatus = "running"
	ReportJobDone    ReportJobStatus = "done"
	ReportJobFailed  ReportJobStatus = "failed"
)

// Steps a running report job reports back, so a client can show what is taking
// the time.
const (
	ReportJobStepCollectingData = "collecting_data"
	ReportJobStepRendering      = "rendering"
	ReportJobStepEmailing       = "emailing"
)

// ReportJob tracks one asynchronous report file creation. Everything the worker
// needs to run without the original request is stored on the job, so a queued job
// survives a restart of the service.
type ReportJob struct {
	Id           string          `bson:"_id" json:"id,omitempty"`
	ReportId     string          `json:"reportId,omitempty"`
	Status       ReportJobStatus `json:"status,omitempty"`
	Step         string          `json:"step,omitempty"`
	ReportFileId string          `json:"reportFileId,omitempty"`
	Error        string          `json:"error,omitempty"`
	CreatedAt    time.Time       `json:"createdAt,omitempty"`
	StartedAt    *time.Time      `json:"startedAt,omitempty"`
	FinishedAt   *time.Time      `json:"finishedAt,omitempty"`
	UserId       string          `json:"-"` // internal use
	Request      Report          `json:"-"` // internal use
	SendEmail    bool            `json:"-"` // internal use
	Heartbeat    *time.Time      `json:"-"` // internal use
}

// Done reports whether the job reached a final state.
func (j ReportJob) Done() bool {
	return j.Status == ReportJobDone || j.Status == ReportJobFailed
}

type FromTo = struct {
	Name  string
	Email string
}

type SendRequest struct {
	// "From" recipient
	// required: true
	From struct {
		// Optional name
		// example: John Doe
		Name string
		// Email address
		// example: john@example.com
		// required: true
		Email string
	}

	// "To" recipients
	To []struct {
		// Optional name
		// example: Jane Doe
		Name string
		// Email address
		// example: jane@example.com
		// required: true
		Email string
	}

	// Cc recipients
	Cc []struct {
		// Optional name
		// example: Manager
		Name string
		// Email address
		// example: manager@example.com
		// required: true
		Email string
	}

	// Bcc recipients email addresses only
	// example: ["jack@example.com"]
	Bcc []string

	// Optional Reply-To recipients
	ReplyTo []struct {
		// Optional name
		// example: Secretary
		Name string
		// Email address
		// example: secretary@example.com
		// required: true
		Email string
	}

	// Subject
	// example: Mailpit message via the HTTP API
	Subject string

	// Message body (text)
	// example: Mailpit is awesome!
	Text string

	// Message body (HTML)
	// example: <div style="text-align:center"><p style="font-family: arial; font-size: 24px;">Mailpit is <b>awesome</b>!</p><p><img src="cid:mailpit-logo" /></p></div>
	HTML string

	// Attachments
	Attachments []struct {
		// Base64-encoded string of the file content
		// required: true
		// example: iVBORw0KGgoAAAANSUhEUgAAAEEAAAA8CAMAAAAOlSdoAAAACXBIWXMAAAHrAAAB6wGM2bZBAAAAS1BMVEVHcEwRfnUkZ2gAt4UsSF8At4UtSV4At4YsSV4At4YsSV8At4YsSV4At4YsSV4sSV4At4YsSV4At4YtSV4At4YsSV4At4YtSV8At4YsUWYNAAAAGHRSTlMAAwoXGiktRE5dbnd7kpOlr7zJ0d3h8PD8PCSRAAACWUlEQVR42pXT4ZaqIBSG4W9rhqQYocG+/ys9Y0Z0Br+x3j8zaxUPewFh65K+7yrIMeIY4MT3wPfEJCidKXEMnLaVkxDiELiMz4WEOAZSFghxBIypCOlKiAMgXfIqTnBgSm8CIQ6BImxEUxEckClVQiHGj4Ba4AQHikAIClwTE9KtIghAhUJwoLkmLnCiAHJLRKgIMsEtVUKbBUIwoAg2C4QgQBE6l4VCnApBgSKYLLApCnCa0+96AEMW2BQcmC+Pr3nfp7o5Exy49gIADcIqUELGfeA+bp93LmAJp8QJoEcN3C7NY3sbVANixMyI0nku20/n5/ZRf3KI2k6JEDWQtxcbdGuAqu3TAXG+/799Oyyas1B1MnMiA+XyxHp9q0PUKGPiRAau1fZbLRZV09wZcT8/gHk8QQAxXn8VgaDqcUmU6O/r28nbVwXAqca2mRNtPAF5+zoP2MeN9Fy4NgC6RfcbgE7XITBRYTtOE3U3C2DVff7pk+PkUxgAbvtnPXJaD6DxulMLwOhPS/M3MQkgg1ZFrIXnmfaZoOfpKiFgzeZD/WuKqQEGrfJYkyWf6vlG3xUgTuscnkNkQsb599q124kdpMUjCa/XARHs1gZymVtGt3wLkiFv8rUgTxitYCex5EVGec0Y9VmoDTFBSQte2TfXGXlf7hbdaUM9Sk7fisEN9qfBBTK+FZcvM9fQSdkl2vj4W2oX/bRogO3XasiNH7R0eW7fgRM834ImTg+Lg6BEnx4vz81rhr+MYPBBQg1v8GndEOrthxaCTxNAOut8WKLGZQl+MPz88Q9tAO/hVuSeqQAAAABJRU5ErkJggg==
		Content string
		// Filename
		// required: true
		// example: mailpit.png
		Filename string
		// Optional Content Type for the the attachment.
		// If this field is not set (or empty) then the content type is automatically detected.
		// required: false
		// example: image/png
		ContentType string
		// Optional Content-ID (`cid`) for attachment.
		// If this field is set then the file is attached inline.
		// required: false
		// example: mailpit-logo
		ContentID string
	}

	// Mailpit tags
	// example: ["Tag 1","Tag 2"]
	Tags []string

	// Optional headers in {"key":"value"} format
	// example: {"X-IP":"1.2.3.4"}
	Headers map[string]string
}

func (s *SendRequest) Send(remoteAddress string) (messageId string, err error) {
	body, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	req, err := http.NewRequest(http.MethodPost, remoteAddress+"/api/v1/send", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode > 299 {
		return "", fmt.Errorf("unexpected statuscode %v : %v", resp.StatusCode, string(respBody))
	}
	return string(respBody), nil

}
