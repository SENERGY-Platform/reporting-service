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

package api

const (
	HeaderAuthorization = "Authorization"
	HeaderRequestID     = "X-Request-ID"
	UserIdKey           = "UserId"
)

const (
	HealthCheckPath = "/health-check"
)

const (
	MessageSomethingWrong     = "something went wrong"
	MessageParseError         = "failed to parse request"
	MessageJobNotFound        = "report job not found"
	MessageReportNotFound     = "report not found"
	MessageReportFileNotFound = "report file not found"
	MessageUnauthorized       = "report engine rejected the authorization"
	// MessageReportAccessDenied is the refusal of a report. The template endpoints have
	// their own sentence, so a client is never told about a template it did not ask for.
	MessageReportAccessDenied = "no access to this report"
)
