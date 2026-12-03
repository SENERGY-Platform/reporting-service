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

package models

import (
	snrgyModels "github.com/SENERGY-Platform/models/go/models"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/connection_log"
)

type DeviceState struct {
	snrgyModels.Device
	DisplayName string     `json:"display_name"`
	LogHistory  LogHistory `json:"log_history"`
	// Quality is only set for a deviceQuery with withConnectionQuality, so the JSON of
	// other reports stays as it was.
	Quality *connection_log.DeviceQuality `json:"quality,omitempty"`
}

// DeviceQualityResult is what a deviceQuery with withConnectionQuality turns into.
// The thresholds and the timezone are the ones the service judged with.
type DeviceQualityResult struct {
	Devices    []DeviceState                     `json:"devices"`
	Since      string                            `json:"since,omitempty"`
	Until      string                            `json:"until,omitempty"`
	Timezone   string                            `json:"timezone,omitempty"`
	Thresholds *connection_log.QualityThresholds `json:"thresholds,omitempty"`
}
type LogHistory struct {
	Values [][3]interface{} `json:"values"`
}
