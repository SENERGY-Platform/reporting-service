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
	"sort"
	"time"

	connectionLogModels "github.com/SENERGY-Platform/connection-log/pkg/model"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/connection_log"
	jsreportModels "github.com/SENERGY-Platform/reporting-service/pkg/apis/jsreport/models"
)

// addDevicesWithoutHistory adds an empty history for each device the quality answer
// knows but the history does not, because a device with no_data is a finding and must
// not drop out of the list. The ids are added in order, so two runs agree.
func addDevicesWithoutHistory(states []connectionLogModels.ResourceHistoricalStates, quality map[string]connection_log.DeviceQuality) []connectionLogModels.ResourceHistoricalStates {
	have := make(map[string]bool, len(states))
	for _, s := range states {
		have[s.ID] = true
	}
	missing := make([]string, 0)
	for id := range quality {
		if !have[id] {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	for _, id := range missing {
		states = append(states, connectionLogModels.ResourceHistoricalStates{ID: id})
	}
	return states
}

// qualityResult wraps the devices with the thresholds and the timezone, which are
// the same for all devices and so are reported once.
func qualityResult(devices []jsreportModels.DeviceState, quality connection_log.ConnectionQuality) jsreportModels.DeviceQualityResult {
	if devices == nil {
		devices = []jsreportModels.DeviceState{}
	}
	result := jsreportModels.DeviceQualityResult{Devices: devices, Timezone: quality.Timezone}
	if !quality.Since.IsZero() {
		result.Since = quality.Since.Format(time.RFC3339)
		result.Until = quality.Until.Format(time.RFC3339)
		result.Thresholds = &quality.Thresholds
	}
	return result
}
