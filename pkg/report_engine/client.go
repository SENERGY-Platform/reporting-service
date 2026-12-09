/*
 * Copyright 2024 InfAI (CC SES)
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
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	connectionLogModels "github.com/SENERGY-Platform/connection-log/pkg/model"
	snrgyModels "github.com/SENERGY-Platform/models/go/models"
	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/anomaly_detection"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/connection_log"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/device_manager"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/device_repository"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/figures"
	jsreportModels "github.com/SENERGY-Platform/reporting-service/pkg/apis/jsreport/models"
	"github.com/SENERGY-Platform/reporting-service/pkg/config"
	"github.com/SENERGY-Platform/reporting-service/pkg/util"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/SENERGY-Platform/reporting-service/pkg/apis/senergy_db_v3"
	"github.com/SENERGY-Platform/service-commons/pkg/jwt"
	timescaleModels "github.com/SENERGY-Platform/timescale-wrapper/pkg/model"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

var dataPointsTSDBCounter = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "reporting_queried_datapoints_tsdb_total",
	Help: "Total number of data points queried from Timescale DB for report creation",
}, []string{"user_id", "report_id"})

type Client struct {
	Driver        ReportingDriver
	DBClient      *senergy_db_v3.Client
	Config        *config.Config
	DeviceManager *device_manager.Client
	ConnectionLog *connection_log.Client
	// Figures is nil without FIGURES_URL, which makes a figuresQuery fail instead of
	// calling a made-up address.
	Figures          *figures.Client
	DeviceRepository *device_repository.Client
	// Anomalies is nil without ANOMALY_DETECTION_URL, which makes an anomalyQuery fail.
	Anomalies *anomaly_detection.Client
	// Permissions holds who may read, change and share a template or a report. The
	// service refuses every one of those decisions without it.
	Permissions Permissions
	// Tokens obtains user tokens from keycloak for the report jobs. It is created once
	// per process by NewTokenSource and caches the tokens it hands out.
	Tokens *jwt.JWTGrantTokenSource
	// now is the clock of a run, replaceable in tests.
	now func() time.Time
	// jobs is shared between the api handlers and the report job workers. It is a
	// pointer because gin handlers receive a copy of the Client.
	jobs *jobQueue
}

// NewClient creates a new client with the given reporting driver and permissions.
//
// Parameters:
// - driver: The reporting driver to use.
// - permissions: The permissions-v2 client that decides who may read and change what.
//
// Returns:
// - client: The newly created client.
func NewClient(driver ReportingDriver, config *config.Config, permissions Permissions) *Client {
	// Wrapped here and not at the call sites, so that the start and the backfill run
	// under the same deadline as a request.
	permissions = newBoundedPermissions(permissions, permissionsTimeout)
	dbClient := senergy_db_v3.NewClient(
		config.SNRGY.Url,
		config.SNRGY.Port,
	)
	deviceManagerClient := device_manager.NewClient(
		config.SNRGY.Url,
		config.SNRGY.Port,
	)
	connectionLogClient := connection_log.NewClient(
		config.SNRGY.Url,
		config.SNRGY.Port,
	)
	timeout := FiguresTimeout(config)
	client := &Client{Driver: driver, DBClient: dbClient, Config: config, DeviceManager: deviceManagerClient, ConnectionLog: connectionLogClient, Permissions: permissions, jobs: newJobQueue()}
	// A locationQuery needs the device repository without figures.
	client.DeviceRepository = device_repository.NewClient(config.SNRGY.Url, config.SNRGY.Port, timeout)
	if config.Figures.Url != "" {
		client.Figures = figures.NewClient(config.Figures.Url, timeout)
	}
	if config.AnomalyDetection.Url != "" {
		client.Anomalies = anomaly_detection.NewClient(config.AnomalyDetection.Url, timeout)
	}
	return client
}

// CreateReportFile creates a report file with the given ID and data.
//
// Parameters:
// - id: The ID of the report to create.
// - data: A map of report objects.
// - authTokenString: The authentication token string.
//
// Returns:
// - err: An error if the operation fails.
func (r *Client) CreateReportFile(reportRequest lib.Report, authTokenString string) (resultReport lib.Report, reportFileId string, err error) {
	resultReport, reportFileId, _, err = r.CreateReportFileWithProgress(reportRequest, authTokenString, nil)
	return
}

// CreateReportFileWithProgress does the same as CreateReportFile and reports the
// step it is working on through onStep, which lets a caller expose progress while
// the report is being built. onStep may be nil. nothingToSend is true when the
// template flagged the rendered file as having nothing to report; the file is stored
// all the same.
func (r *Client) CreateReportFileWithProgress(reportRequest lib.Report, authTokenString string, onStep func(step string)) (resultReport lib.Report, reportFileId string, nothingToSend bool, err error) {
	reportRequest, err = r.ensureReportModel(reportRequest, authTokenString)
	if err != nil {
		return
	}

	// Checked against the name, because that is what the engine resolves the template
	// by; the id the report carries does not have to name the same template.
	if err = r.assertReportTemplateReadable(reportRequest.TemplateName, authTokenString); err != nil {
		return
	}

	// set report file data
	reportStep(onStep, lib.ReportJobStepCollectingData)
	reportData, err := r.setReportFileData(reportRequest.Data, authTokenString, reportRequest.Id)
	if err != nil {
		return
	}

	// create the actual report file using the underlying driver
	reportStep(onStep, lib.ReportJobStepRendering)
	reportFileId, reportFileType, reportFileLink, nothingToSend, err := r.Driver.CreateReport(reportRequest.Name, reportRequest.TemplateName, reportData, authTokenString)
	if err != nil {
		return
	}

	// add the report file model to the report model
	reportRequest.ReportFiles = append(reportRequest.ReportFiles, lib.ReportFile{Id: reportFileId, Type: reportFileType, Link: reportFileLink, CreatedAt: time.Now()})
	err = r.UpdateReportModel(reportRequest, authTokenString)
	if err != nil {
		return
	}

	resultReport = reportRequest
	return
}

// ensureReportModel returns the stored report model for a request, creating it if
// the request does not point at an existing one. The report files and creation date
// of the stored model are carried over, because the request only describes what to
// render, not what has been rendered before.
func (r *Client) ensureReportModel(reportRequest lib.Report, authTokenString string) (report lib.Report, err error) {
	if reportRequest.Id != "" {
		// A run appends a report file to the report, so it needs the right to write it
		// and not only to read it.
		stored, e := r.reportWithPermission(reportRequest.Id, authTokenString, permV2.Write)
		if e != nil && !errors.Is(e, mongo.ErrNoDocuments) {
			return report, e
		}
		if stored.Id != "" {
			// A run writes the request back, queries and all, so it is refused here
			// already and not only after the file has been rendered.
			if e = r.assertMayChange(reportRequest, stored, authTokenString); e != nil {
				return report, e
			}
			reportRequest.ReportFiles = stored.ReportFiles
			reportRequest.CreatedAt = stored.CreatedAt
			return reportRequest, nil
		}
	}
	return r.SaveReportModel(reportRequest, authTokenString)
}

func reportStep(onStep func(step string), step string) {
	if onStep != nil {
		onStep(step)
	}
}

// setReportFileData recursively sets report data based on the input data and authorization token.
//
// Parameters:
// - data: A map of ReportObject containing the report data.
// - authToken: A string representing the authorization token.
// Returns:
// - resultData: A map of interface{} containing the processed report data.
// - err: An error if the operation fails.
func (r *Client) setReportFileData(data map[string]lib.ReportObject, authToken string, reportId string) (resultData map[string]interface{}, err error) {
	resultData = make(map[string]interface{}, len(data))
	claims, err := jwt.Parse(authToken)
	if err != nil {
		return
	}
	userId := claims.GetUserId()
	for key, value := range data {
		if value.FiguresQuery != nil {
			var figuresResult lib.FiguresResult
			figuresResult, err = r.figuresData(authToken, *value.FiguresQuery)
			if err != nil {
				return nil, fmt.Errorf("report object %s: %w", key, err)
			}
			resultData[key] = figuresResult
			continue
		}
		if value.LocationQuery != nil {
			var locationResult lib.LocationResult
			locationResult, err = r.locationData(authToken, *value.LocationQuery)
			if err != nil {
				return nil, fmt.Errorf("report object %s: %w", key, err)
			}
			resultData[key] = locationResult
			continue
		}
		if value.AnomalyQuery != nil {
			var anomalyResult lib.AnomalyResult
			anomalyResult, err = r.anomalyData(authToken, *value.AnomalyQuery)
			if err != nil {
				return nil, fmt.Errorf("report object %s: %w", key, err)
			}
			resultData[key] = anomalyResult
			continue
		}
		if value.ThingQuery != nil {
			var thingResult lib.ThingResult
			thingResult, err = r.thingData(authToken, *value.ThingQuery)
			if err != nil {
				return nil, fmt.Errorf("report object %s: %w", key, err)
			}
			resultData[key] = thingResult
			continue
		}
		switch value.ValueType {
		case "string", "int", "float", "float64":
			if value.Value != nil {
				resultData[key] = value.Value
			} else if value.Query != nil {
				var responseData []interface{}
				err = r.updateStartAndEndDate(&value)
				if err != nil {
					return
				}
				queryOptions := queryOptionsOf(value)
				if value.Query.DeviceGroupId != nil {
					var mode string
					mode, err = queryOptions.GroupMode()
					if err != nil {
						return
					}
					if mode == lib.DeviceGroupModePerDevice {
						return nil, errors.New("report object " + key + ": device group mode " + mode + " needs value type array")
					}
				}
				var fetched int
				responseData, fetched, err = r.DBClient.Query(authToken, *value.Query, queryOptions)
				if err != nil {
					return
				}
				dataPointsTSDBCounter.WithLabelValues(userId, reportId).Add(float64(fetched))
				responseData = r.filterQueryValues(responseData)
				if len(responseData) > 0 {
					resultData[key] = responseData[0]
				}
			} else {
				delete(resultData, key)
			}
		case "object":
			resultData[key], err = r.setReportFileData(value.Fields, authToken, reportId)
			if err != nil {
				return
			}
			if len(resultData[key].(map[string]interface{})) == 0 {
				delete(resultData, key)
			}
		case "array":
			if value.Value != nil {
				resultData[key] = value.Value
			} else if len(value.Children) > 0 {
				var arrayData map[string]interface{}
				arrayData, err = r.setReportFileData(value.Children, authToken, reportId)
				if err != nil {
					return
				}
				// convert map[string]interface{} to []interface{}
				var dataSlice []interface{}
				//order slice
				var keys []int
				for k := range arrayData {
					var i int
					i, err = strconv.Atoi(k)
					if err != nil {
						return
					}
					keys = append(keys, i)
				}
				sort.Ints(keys)
				for _, k := range keys {
					dataSlice = append(dataSlice, arrayData[strconv.Itoa(k)])
				}
				resultData[key] = dataSlice
				if len(resultData[key].([]interface{})) == 0 {
					delete(resultData, key)
				}
			} else if value.Query != nil {
				var responseData []interface{}
				err = r.updateStartAndEndDate(&value)
				if err != nil {
					return nil, err
				}
				queryOptions := queryOptionsOf(value)
				if value.Query.DeviceGroupId != nil {
					var mode string
					mode, err = queryOptions.GroupMode()
					if err != nil {
						return
					}
					if mode == lib.DeviceGroupModePerDevice {
						resultData[key], err = r.queryPerDevice(authToken, *value.Query, queryOptions, userId, reportId)
						if err != nil {
							return
						}
						continue
					}
				}
				var fetched int
				responseData, fetched, err = r.DBClient.Query(authToken, *value.Query, queryOptions)
				if err != nil {
					return
				}
				dataPointsTSDBCounter.WithLabelValues(userId, reportId).Add(float64(fetched))
				responseData = r.filterQueryValues(responseData)
				resultData[key] = responseData
			} else if value.DeviceQuery != nil {
				var responseDataDevices []snrgyModels.Device
				var responseDataStates []connectionLogModels.ResourceHistoricalStates

				// get the duration from the last field
				var duration time.Duration
				duration, err = ParseDuration(*value.DeviceQuery.Last)
				if err != nil {
					return
				}

				// get device data
				responseDataDevices, err = r.DeviceManager.Query(authToken)

				if err != nil {
					return
				}

				// make ids list
				deviceIds := make([]string, 0)
				for _, device := range responseDataDevices {
					deviceIds = append(deviceIds, device.Id)
				}

				// one clock reading for the history and the quality, so both cover the same period
				now := r.clock()

				// get device states data
				responseDataStates, err = r.ConnectionLog.Query(authToken, deviceIds, duration)
				if err != nil {
					return
				}

				// A failing quality query fails the run: a report without the findings
				// looks like a plant without findings.
				var quality connection_log.ConnectionQuality
				withQuality := value.DeviceQuery.WithConnectionQuality != nil && *value.DeviceQuery.WithConnectionQuality
				// Also asked with an empty device list: the answer carries the period and the
				// thresholds the report prints, and a run that silently drops them renders an
				// empty table that reads like a plant without findings.
				if withQuality {
					quality, err = r.ConnectionLog.Quality(authToken, deviceIds, now.Add(-duration), now)
					if err != nil {
						return nil, fmt.Errorf("report object %s: %w", key, err)
					}
				}
				qualityById := make(map[string]connection_log.DeviceQuality, len(quality.Devices))
				for _, deviceQuality := range quality.Devices {
					qualityById[deviceQuality.Id] = deviceQuality
				}
				if withQuality {
					responseDataStates = addDevicesWithoutHistory(responseDataStates, qualityById)
				}
				// make request data by putting the device and states data together,
				// keep the old format, so the template does not need to be changed
				var requestData []jsreportModels.DeviceState
				for _, device := range responseDataDevices {
					for _, deviceStates := range responseDataStates {
						if deviceStates.ID == device.Id {
							var logHistory jsreportModels.LogHistory
							// start with previous state, so the graph is not empty, buit only use it, if it is not nil (device was registered during the last reporting days cycle)
							if deviceStates.PrevState != nil {
								logHistory.Values = append(logHistory.Values, [][3]interface{}{
									// cut the timeline at the desired duration (from the request)
									{now.Add(-duration).Unix(), deviceStates.PrevState.Connected, now.Add(-duration)},
								}...)
							}

							for _, deviceState := range deviceStates.States {
								logHistory.Values = append(logHistory.Values, [][3]interface{}{
									{deviceState.Time.Unix(), deviceState.Connected, deviceState.Time},
								}...)
							}
							// set correct device name
							if device.Attributes != nil && hasAttributeWithKey(device.Attributes, "shared/nickname") {
								for _, attr := range device.Attributes {
									if attr.Key == "shared/nickname" {
										device.Name = attr.Value
										break
									}
								}
							}
							if withQuality && logHistory.Values == nil {
								// A device with no history at all is the finding this branch
								// exists for, and a template that counts the entries must not
								// break on it.
								logHistory.Values = [][3]interface{}{}
							}
							state := jsreportModels.DeviceState{
								Device:      device,
								DisplayName: device.Name,
								LogHistory:  logHistory,
							}
							if deviceQuality, ok := qualityById[device.Id]; ok {
								state.Quality = &deviceQuality
							}
							requestData = append(requestData, state)
						}
					}
				}
				if withQuality {
					resultData[key] = qualityResult(requestData, quality)
				} else {
					resultData[key] = requestData
				}
			}
		}
	}
	return
}

// queryOptionsOf treats a query sent without options like one with empty options.
func queryOptionsOf(object lib.ReportObject) lib.QueryOptions {
	if object.QueryOptions == nil {
		return lib.QueryOptions{}
	}
	return *object.QueryOptions
}

// queryPerDevice resolves a device group query into one entry per response element,
// named like the devices of a device query.
func (r *Client) queryPerDevice(authToken string, query timescaleModels.QueriesRequestElement, queryOptions lib.QueryOptions, userId string, reportId string) ([]lib.DeviceSeries, error) {
	series, fetched, err := r.DBClient.QueryPerDevice(authToken, query, queryOptions)
	if err != nil {
		return nil, err
	}
	dataPointsTSDBCounter.WithLabelValues(userId, reportId).Add(float64(fetched))
	names := r.deviceNames(authToken, series)
	for i := range series {
		series[i].Values = r.filterQueryValues(series[i].Values)
		if series[i].Values == nil {
			// templates iterate over values, which must not be null for a device without data
			series[i].Values = []interface{}{}
		}
		series[i].Name = names[series[i].DeviceId]
		if series[i].Name == "" {
			series[i].Name = series[i].DeviceId
		}
	}
	return series, nil
}

// deviceNames maps the ids of the given series to display names. Names are cosmetic,
// so a failing lookup leaves every series with its id instead of failing the report.
func (r *Client) deviceNames(authToken string, series []lib.DeviceSeries) map[string]string {
	names := map[string]string{}
	var ids []string
	for _, entry := range series {
		if _, seen := names[entry.DeviceId]; !seen {
			names[entry.DeviceId] = ""
			ids = append(ids, entry.DeviceId)
		}
	}
	if len(ids) == 0 {
		return names
	}
	devices, err := r.DeviceManager.QueryByIds(authToken, ids)
	if err != nil {
		util.Logger.Warn("could not resolve device names, using device ids", "error", err)
		return names
	}
	for _, device := range devices {
		names[device.Id] = deviceDisplayName(device)
	}
	return names
}

// deviceDisplayName prefers the shared nickname over the device name.
func deviceDisplayName(device snrgyModels.Device) string {
	for _, attr := range device.Attributes {
		if attr.Key == "shared/nickname" && attr.Value != "" {
			return attr.Value
		}
	}
	return device.Name
}

func (r *Client) filterQueryValues(queryValues []interface{}) (filteredData []interface{}) {
	for _, value := range queryValues {
		if value != nil {
			filteredData = append(filteredData, value)
		} else {
			filteredData = append(filteredData, 0)
		}
	}
	return
}

// updateStartAndEndDate rolls the configured start and end date of a query forward
// into the current month or year. A query without a time range and an offset that
// was not sent are both valid, so neither may be dereferenced blindly.
func (r *Client) updateStartAndEndDate(object *lib.ReportObject) (err error) {
	if object.QueryOptions == nil || object.Query == nil || object.Query.Time == nil {
		return nil
	}
	if object.QueryOptions.RollingStartDate != nil && object.Query.Time.Start != nil {
		rolled, e := rollDate(*object.Query.Time.Start, *object.QueryOptions.RollingStartDate, object.QueryOptions.StartOffset)
		if e != nil {
			return e
		}
		*object.Query.Time.Start = rolled
	}
	if object.QueryOptions.RollingEndDate != nil && object.Query.Time.End != nil {
		rolled, e := rollDate(*object.Query.Time.End, *object.QueryOptions.RollingEndDate, object.QueryOptions.EndOffset)
		if e != nil {
			return e
		}
		*object.Query.Time.End = rolled
	}
	return nil
}

// rollDate moves date into the current month or year, keeping the day of month and
// the offset in minutes that the stored date carries.
func rollDate(date string, rolling string, offsetMinutes *int) (string, error) {
	parsed, err := time.Parse(time.RFC3339, date)
	if err != nil {
		return "", err
	}
	offset := time.Duration(0)
	if offsetMinutes != nil {
		offset = time.Minute * time.Duration(*offsetMinutes)
	}
	parsed = parsed.Add(-offset)
	newDate := parsed
	switch rolling {
	case "month":
		newDate = time.Date(time.Now().Year(), time.Now().Month(), parsed.Day(), 0, 0, 0, 0, time.UTC)
	case "year":
		newDate = time.Date(time.Now().Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC)
	}
	return newDate.Add(offset).Format(time.RFC3339), nil
}

// DownloadReportFile downloads a report file with the given file ID from the given report.
//
// Parameters:
// - reportId: The ID of the report to download the file from.
// - fileId: The ID of the file to download.
// - authTokenString: The authentication token string.
//
// Returns:
// - content: The content of the file.
// - contentType: The content type of the file.
// - fileTypeExtension: The file type extension of the report.
// - err: An error if the operation fails.
func (r *Client) DownloadReportFile(reportId string, fileId string, authTokenString string) (content []byte, contentType string, fileTypeExtension string, err error) {
	report, err := r.reportWithPermission(reportId, authTokenString, permV2.Read)
	if err != nil {
		return
	}
	if err = assertFileOfReport(report, fileId); err != nil {
		return
	}
	content, contentType, fileTypeExtension, err = r.Driver.GetReportContent(fileId, authTokenString)
	if err != nil {
		return
	}
	return content, contentType, fileTypeExtension, err
}

// DeleteCreatedReportFile deletes a report file with the given file ID from the given report.
//
// Parameters:
// - reportId: The ID of the report to delete the file from.
// - fileId: The ID of the file to delete.
// - authTokenString: The authentication token string.
//
// Returns:
// - err: An error if the operation fails.
func (r *Client) DeleteCreatedReportFile(reportId string, fileId string, authTokenString string) (err error) {
	// removing a file changes the report, so reading it is not enough
	report, err := r.reportWithPermission(reportId, authTokenString, permV2.Write)
	if err != nil {
		fmt.Println(err.Error())
		return
	}
	if err = assertFileOfReport(report, fileId); err != nil {
		return
	}
	// Both checked before the engine deletes anything, which cannot be undone.
	if err = r.assertMayChange(report, report, authTokenString); err != nil {
		return
	}
	err = r.Driver.DeleteCreatedReportFile(fileId, authTokenString)
	if err != nil {
		fmt.Println(err.Error())
		return
	}
	for index, element := range report.ReportFiles {
		if element.Id == fileId {
			report.ReportFiles = append(report.ReportFiles[:index], report.ReportFiles[index+1:]...)
		}
	}
	err = r.UpdateReportModel(report, authTokenString)
	if err != nil {
		fmt.Println(err.Error())
		return
	}
	return
}

// assertFileOfReport refuses a file that the report does not carry. The permission is
// held on the report, while the engine knows nothing of reports and hands out any file
// by its id, so without this check the right to read one report would reach the files
// of every other. The refusal is a not found, which does not say whether the file
// exists under some other report.
func assertFileOfReport(report lib.Report, fileId string) error {
	if fileId != "" {
		for _, file := range report.ReportFiles {
			if file.Id == fileId {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: report file %s", lib.ErrReportFileNotFound, fileId)
}

// SaveReportModel saves a report to the MongoDB database.
//
// Parameters:
// - templateId: A string representing the ID of the report template.
// - data: A map of ReportObject containing the report data.
// - authTokenString: A string representing the authorization token.
//
// Returns:
// - err: An error if the operation fails.
func (r *Client) SaveReportModel(report lib.Report, authTokenString string) (savedReport lib.Report, err error) {
	claims, err := jwt.Parse(authTokenString)
	if err != nil {
		return
	}
	if r.Permissions == nil {
		return lib.Report{}, errNoPermissions
	}
	report.Id = uuid.New().String()
	report.UserId = claims.GetUserId()
	if report.UserId == "" {
		return lib.Report{}, fmt.Errorf("%w: the token names no user", lib.ErrUnauthorized)
	}
	// Cron and EmailReceivers need no check here, unlike in UpdateReportModel: the
	// caller becomes owner and administrator of this report, so a schedule set here
	// runs under their own rights and reaches no data they may not read anyway.
	ts, err := calculateNextSchedule(report)
	if err != nil {
		return
	}
	report.ScheduledFor = ts
	report.CreatedAt = time.Now()
	// Written before the report is stored, so a report can never exist without an
	// owner entry, which would make it unreadable for everyone.
	_, permErr, code := r.Permissions.SetPermission(permV2.InternalAdminToken, ReportsTopic, report.Id, ownerPermissions(report.UserId))
	if permErr != nil {
		return lib.Report{}, permissionError("set the permissions of report "+report.Id, permErr, code)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	_, err = Reports().InsertOne(ctx, report)
	if err != nil {
		// a report that was not stored must not leave a permission entry behind
		if removeErr, removeCode := r.Permissions.RemoveResource(permV2.InternalAdminToken, ReportsTopic, report.Id); removeErr != nil {
			util.Logger.Error("could not remove the permissions of a report that was not stored", "error", removeErr, "code", removeCode, "report_id", report.Id)
		}
		return lib.Report{}, err
	}
	report.MayAdministrate = true
	savedReport = report
	return
}

// UpdateReportModel updates a report in the MongoDB database.
//
// Parameters:
// - report: A Report representing the report to update.
// - authTokenString: A string representing the authorization token.
//
// Returns:
// - err: An error if the operation fails.
func (r *Client) UpdateReportModel(report lib.Report, authTokenString string) (err error) {
	stored, err := r.reportWithPermission(report.Id, authTokenString, permV2.Write)
	if err != nil {
		return err
	}
	// The owner stays whoever created the report: the scheduled runs exchange a token
	// for them, so a shared editor must not take the schedule over. This is no input
	// of the caller and is therefore taken over silently rather than refused.
	report.UserId = stored.UserId
	if err = r.assertMayChange(report, stored, authTokenString); err != nil {
		return err
	}
	ts, err := calculateNextSchedule(report)
	if err != nil {
		return
	}
	report.ScheduledFor = ts
	report.UpdatedAt = time.Now()
	if report.ReportFiles == nil {
		report.ReportFiles = stored.ReportFiles
		report.CreatedAt = stored.CreatedAt
	}
	ctx, cancel := dbCtx()
	defer cancel()
	// Not an upsert: a report is only ever created through SaveReportModel, which also
	// writes its permissions. An id without them does not get this far.
	_, err = Reports().ReplaceOne(ctx, bson.M{"_id": report.Id}, report)
	return
}

// administrateNeededFor says whether an update may only be made by an administrator
// of the report, and why. A scheduled run renders under the owner's token and mails
// the result, so a report that carries a cron is closed to an editor completely: its
// queries decide what is read under a foreign identity, and whoever decides that has
// to be allowed to switch the schedule off as well. A report without a cron stays
// open to an editor, except for setting the cron and for the receivers, which is how
// such a run would be set up in the first place.
func administrateNeededFor(report lib.Report, stored lib.Report) (needed bool, why string) {
	switch {
	case stored.Cron != "":
		return true, "is scheduled"
	case report.Cron != "":
		return true, "would be scheduled"
	case !slices.Equal(report.EmailReceivers, stored.EmailReceivers):
		return true, "would mail to other receivers"
	}
	return false, ""
}

// assertMayChange refuses a change that only an administrator of the report may make.
// The refusal is deliberate: taking the fields over silently would hide from the
// caller that the report is not theirs to schedule.
func (r *Client) assertMayChange(report lib.Report, stored lib.Report, authTokenString string) error {
	needed, why := administrateNeededFor(report, stored)
	if !needed {
		return nil
	}
	mayAdministrate, err := r.hasPermission(ReportsTopic, report.Id, permV2.Administrate, authTokenString)
	if err != nil {
		return err
	}
	if !mayAdministrate {
		return fmt.Errorf("%w: %s %s %s", lib.ErrAccessDenied, ReportsTopic, report.Id, why)
	}
	return nil
}

// DeleteReport deletes a report model and created files by its ID.
//
// Parameters:
// - id: The ID of the report to delete.
// - authTokenString: The authentication token string.
// - admin: A boolean indicating whether the deletion is performed by an admin.
//
// Returns:
// - err: An error if the operation fails.
func (r *Client) DeleteReport(id string, authTokenString string, admin bool) (err error) {
	report, err := r.reportForAdmin(id, authTokenString, admin, permV2.Administrate)
	if err != nil {
		return
	}
	for _, element := range report.ReportFiles {
		err = r.Driver.DeleteCreatedReportFile(element.Id, authTokenString)
		if err != nil {
			return
		}
	}
	ctx, cancel := dbCtx()
	defer cancel()
	res := Reports().FindOneAndDelete(ctx, bson.M{"_id": id})
	if res.Err() != nil {
		return res.Err()
	}
	if r.Permissions != nil {
		// The report is gone either way, so a permission entry left behind goes to the
		// log and not to the caller, who cannot act on it.
		if removeErr, code := r.Permissions.RemoveResource(permV2.InternalAdminToken, ReportsTopic, id); removeErr != nil {
			util.Logger.Error("report deleted, its permissions were not removed", "error", removeErr, "code", code, "report_id", id)
		}
	}
	return nil
}

// GetReportModel GetReport retrieves a report from the MongoDB database based on the provided ID and authentication token.
//
// Parameters:
// - id: A string representing the ID of the report to retrieve.
// - authTokenString: A string representing the authentication token.
//
// Returns:
// - report: A Report struct representing the retrieved report.
// - err: An error if the operation fails.
func (r *Client) GetReportModel(id string, authTokenString string) (report lib.Report, err error) {
	report, err = r.reportWithPermission(id, authTokenString, permV2.Read)
	if err != nil {
		return lib.Report{}, err
	}
	administrate, err := r.hasPermission(ReportsTopic, id, permV2.Administrate, authTokenString)
	if err != nil {
		return lib.Report{}, err
	}
	report.MayAdministrate = administrate
	return report, nil
}

// reportWithPermission reads a report after checking that the caller holds the
// permission on it. The stored document is no longer filtered by owner, because a
// shared report belongs to someone else.
func (r *Client) reportWithPermission(id string, authTokenString string, permission permV2.Permission) (lib.Report, error) {
	if err := r.checkPermission(ReportsTopic, id, permission, authTokenString); err != nil {
		return lib.Report{}, err
	}
	return readReport(id)
}

// reportForAdmin is reportWithPermission, except that an admin call skips the check
// the same way it used to skip the owner filter.
func (r *Client) reportForAdmin(id string, authTokenString string, admin bool, permission permV2.Permission) (lib.Report, error) {
	if admin {
		return readReport(id)
	}
	return r.reportWithPermission(id, authTokenString, permission)
}

func readReport(id string) (report lib.Report, err error) {
	ctx, cancel := dbCtx()
	defer cancel()
	if err = Reports().FindOne(ctx, bson.M{"_id": id}).Decode(&report); err != nil {
		return lib.Report{}, err
	}
	return report, nil
}

// GetReportModels retrieves a list of reports from the MongoDB database based on the provided authentication token and query arguments.
//
// Parameters:
// - authTokenString: A string representing the authentication token.
// - args: A map of query arguments, including limit, offset, order, and search.
// - admin: A boolean indicating whether the retrieval is performed by an admin.
//
// Returns:
// - reports: A slice of Report structs representing the retrieved reports.
// - err: An error if the operation fails.
func (r *Client) GetReportModels(authTokenString string, args map[string][]string, admin bool) (reports []lib.Report, err error) {
	opt, err := reportListOptions(args)
	if err != nil {
		return nil, err
	}
	var administrable map[string]bool
	req := bson.M{}
	if !admin {
		// A failing lookup removes the whole answer rather than listing nothing or,
		// worse, everything.
		var ids []string
		if ids, err = r.accessibleIdList(ReportsTopic, permV2.Read, authTokenString); err != nil {
			return nil, err
		}
		if administrable, err = r.permittedAmong(ReportsTopic, ids, permV2.Administrate, authTokenString); err != nil {
			return nil, err
		}
		req = bson.M{"_id": bson.M{"$in": ids}}
		if val, ok := args["search"]; ok && len(val) > 0 {
			req = bson.M{"$and": []bson.M{
				{"_id": bson.M{"$in": ids}},
				{"_id": primitive.Regex{Pattern: regexp.QuoteMeta(val[0]), Options: "i"}},
			}}
		}
	}
	ctx, cancel := dbCtx()
	defer cancel()
	var cur *mongo.Cursor
	cur, err = Reports().Find(ctx, req, opt)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cur.Close(ctx) }()
	for cur.Next(ctx) {
		// create a value into which the single document can be decoded
		var elem lib.Report
		err = cur.Decode(&elem)
		if err != nil {
			return nil, err
		}
		// An admin listing skips every check, so it may administrate each of them.
		// Saying otherwise would make a user interface hide deleting and sharing.
		elem.MayAdministrate = admin || administrable[elem.Id]
		reports = append(reports, elem)
	}
	return reports, cur.Err()
}

// reportListOptions turns the query arguments of a report listing into find
// options. The arguments come straight from the url, so every one of them is
// rejected rather than trusted when it does not parse.
func reportListOptions(args map[string][]string) (*options.FindOptions, error) {
	opt := options.Find()
	if val, ok := args["limit"]; ok && len(val) > 0 {
		limit, err := strconv.ParseInt(val[0], 10, 64)
		if err != nil || limit < 0 {
			return nil, errors.New("invalid limit: " + val[0])
		}
		opt.SetLimit(limit)
	}
	if val, ok := args["offset"]; ok && len(val) > 0 {
		skip, err := strconv.ParseInt(val[0], 10, 64)
		if err != nil || skip < 0 {
			return nil, errors.New("invalid offset: " + val[0])
		}
		opt.SetSkip(skip)
	}
	if val, ok := args["order"]; ok && len(val) > 0 {
		ord := strings.Split(val[0], ":")
		if len(ord) != 2 || ord[0] == "" {
			return nil, errors.New("invalid order, expected <field>:<asc|desc>: " + val[0])
		}
		order := 1
		switch ord[1] {
		case "asc":
		case "desc":
			order = -1
		default:
			return nil, errors.New("invalid order direction: " + ord[1])
		}
		opt.SetSort(bson.D{{Key: ord[0], Value: order}})
	}
	return opt, nil
}

// RunScheduler regularly checks if any reports need to be created based on their cron schedule and handles report creation accordingly.
// The method blocks until any error occurs.
//
// Parameters:
//
// Returns:
// - err: An error if the operation fails.
func (r *Client) RunScheduler(ctx context.Context) error {
	tickerDur, err := time.ParseDuration(r.Config.SchedulerTickerDuration)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(tickerDur)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			util.Logger.Info("scheduler received shutdown signal")
			return ctx.Err()

		case <-ticker.C:
			util.Logger.Debug("running scheduler")
			r.enqueueDueReports()
		}
	}
}

// enqueueDueReports queues a report file creation for every report whose cron
// schedule is due. Rendering happens in the report job workers, so the scheduler
// tick is not held up by a long report and both entry points share one concurrency
// limit.
func (r *Client) enqueueDueReports() {
	due, err := dueReports()
	if err != nil {
		util.Logger.Error("could not get scheduled reports", "error", err)
		return
	}
	for _, report := range due {
		// The schedule is advanced before queueing, because the report stays due
		// until it is and would otherwise be queued again on every tick.
		if err = r.advanceSchedule(report); err != nil {
			util.Logger.Error("could not advance report schedule", "error", err, "report_id", report.Id)
			continue
		}
		var unfinished bool
		unfinished, err = r.hasUnfinishedJob(report.Id)
		if err != nil {
			util.Logger.Error("could not look up running report jobs", "error", err, "report_id", report.Id)
			continue
		}
		if unfinished {
			util.Logger.Warn("skipping scheduled report, a previous run has not finished yet", "report_id", report.Id)
			continue
		}
		var job lib.ReportJob
		job, err = r.insertReportJob(lib.ReportJob{
			ReportId:  report.Id,
			UserId:    report.UserId,
			Request:   report,
			SendEmail: true,
		})
		if err != nil {
			util.Logger.Error("could not queue scheduled report", "error", err, "report_id", report.Id)
			continue
		}
		util.Logger.Info("queued scheduled report", "report_id", report.Id, "job_id", job.Id)
	}
}

// dueReports reads every report whose schedule has passed. The cursor is drained
// before anything is written, so queueing a long list cannot outlive it.
//
// Reports without a cron carry no schedule at all. Mongo compares only within a
// bson type, so a null never matches the date comparison below.
func dueReports() (reports []lib.Report, err error) {
	ctx, cancel := dbCtx()
	defer cancel()
	cur, err := Reports().Find(ctx, bson.M{"scheduledfor": bson.M{"$lt": time.Now()}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = cur.Close(ctx) }()
	for cur.Next(ctx) {
		var report lib.Report
		if err = cur.Decode(&report); err != nil {
			util.Logger.Error("could not decode report", "error", err)
			continue
		}
		reports = append(reports, report)
	}
	return reports, cur.Err()
}

// advanceSchedule writes the next due date of a report. Only that one field is
// updated, so a report that is about to be rendered is not overwritten wholesale.
func (r *Client) advanceSchedule(report lib.Report) error {
	ts, err := calculateNextSchedule(report)
	if err != nil {
		return err
	}
	ctx, cancel := dbCtx()
	defer cancel()
	_, err = Reports().UpdateOne(ctx, bson.M{"_id": report.Id}, bson.M{"$set": bson.M{"scheduledfor": ts}})
	return err
}

// EmailReport sends the specified report file to the email adrdesses specified in the report
//
// Parameters:
// - reportFileId: File ID of the file to send
// - report: Report
// - token: Token of the user to send the report file to
//
// Returns:
// - sent: true if an email has been sent, false otherwise
// - err: An error if the operation fails.
func (r *Client) EmailReport(reportFileId string, report lib.Report, token string) (sent bool, err error) {
	if len(report.EmailReceivers) == 0 {
		return false, nil
	}
	b, contentType, fileTypeExtension, err := r.DownloadReportFile(report.Id, reportFileId, token)
	if err != nil {
		return false, err
	}
	subject := report.EmailSubject
	if len(subject) == 0 {
		subject = r.Config.Mail.Subject
	}
	text := report.EmailText
	if len(text) == 0 {
		text = r.Config.Mail.Text
	}
	email := lib.SendRequest{
		Bcc: report.EmailReceivers,
		From: lib.FromTo{
			Email: r.Config.Mail.From,
		},
		Attachments: []struct {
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
		}{{
			Content:     base64.StdEncoding.EncodeToString(b),
			ContentType: contentType,
			Filename:    AttachmentName(report.Name, fileTypeExtension, time.Now()),
		}},
		Subject: subject,
		Text:    text,
		HTML:    report.EmailHTML,
	}
	_, err = email.Send(r.Config.Mail.MailpitUrl.Value())
	if err != nil {
		return false, err
	}
	return true, nil
}

func calculateNextSchedule(r lib.Report) (t *time.Time, err error) {
	if len(r.Cron) == 0 {
		return nil, nil
	}
	schedule, err := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow).Parse(r.Cron)
	if err != nil {
		return nil, err
	}
	ts := schedule.Next(time.Now())
	return &ts, err
}
