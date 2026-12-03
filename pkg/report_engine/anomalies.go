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
	"errors"
	"fmt"
	"strings"

	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/anomaly_detection"
)

// anomalyData resolves an anomalyQuery with the token of the run.
func (r *Client) anomalyData(authToken string, query lib.AnomalyQuery) (lib.AnomalyResult, error) {
	if r.Anomalies == nil {
		return lib.AnomalyResult{}, errors.New("anomalyQuery needs ANOMALY_DETECTION_URL to be configured")
	}
	if query.Last == nil || *query.Last == "" {
		return lib.AnomalyResult{}, errors.New("anomalyQuery needs last, for example \"7d\"")
	}
	duration, err := ParseDuration(*query.Last)
	if err != nil {
		return lib.AnomalyResult{}, fmt.Errorf("anomalyQuery last: %w", err)
	}
	if duration <= 0 {
		return lib.AnomalyResult{}, errors.New("anomalyQuery last has to be positive")
	}
	for _, handler := range query.Handlers {
		// A handler of nothing but spaces reaches the service as an empty parameter, and an
		// empty parameter there means every handler, so the filter would vanish without a word.
		if strings.TrimSpace(handler) == "" || strings.Contains(handler, ",") {
			return lib.AnomalyResult{}, errors.New("anomalyQuery handlers must not be empty or contain a comma")
		}
	}
	now := r.clock()
	anomalies, truncated, err := r.Anomalies.List(authToken, query.Handlers, now.Add(-duration), now)
	if err != nil {
		return lib.AnomalyResult{}, fmt.Errorf("reading the anomalies from the anomaly detection service: %w", err)
	}
	return buildAnomalyResult(anomalies, truncated), nil
}

// buildAnomalyResult indexes the anomalies by device and keeps their order, which is
// newest first.
func buildAnomalyResult(anomalies []anomaly_detection.Anomaly, truncated bool) lib.AnomalyResult {
	result := lib.AnomalyResult{Anomalies: anomalies, ByDevice: map[string][]anomaly_detection.Anomaly{}, Truncated: truncated}
	if result.Anomalies == nil {
		result.Anomalies = []anomaly_detection.Anomaly{}
	}
	for _, anomaly := range anomalies {
		result.ByDevice[anomaly.Device] = append(result.ByDevice[anomaly.Device], anomaly)
	}
	return result
}
