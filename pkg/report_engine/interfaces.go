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

import "github.com/SENERGY-Platform/reporting-service/lib"

type ReportingDriver interface {
	GetTemplates(string) ([]lib.Template, error)
	GetTemplateById(string, string) (lib.Template, error)
	// CreateReport creates a report with the given ID and data.
	//
	// Parameters:
	// - reportName: The name of the report to create.
	// - templateName: The name of the template to use for the report.
	// - data: A map of report objects, which will be used to fill the report template.
	// - authString: The authentication token string.
	//
	// Returns:
	// - reportId: The ID of the created report.
	// - reportType: The type of the created report.
	// - reportLink: A link to the created report.
	// - nothingToSend: true if the template flagged the rendered report as having nothing to report.
	// - err: An error if the operation fails.
	CreateReport(reportName string, templateName string, data map[string]interface{}, authString string) (reportId string, reportType string, reportLink string, nothingToSend bool, err error)
	// GetReportContent retrieves the content of the report with the given ID.
	//
	// Parameters:
	// - reportId: The ID of the report to retrieve.
	// - authString: The authentication token string.
	//
	// Returns:
	// - data: The content of the report.
	// - headerContentType: The content type of the report.
	// - headerFileExtension: The file type extension of the report.
	// - err: An error if the retrieval fails.
	GetReportContent(reportId string, authString string) (data []byte, headerContentType string, headerFileExtension string, err error)
	DeleteCreatedReportFile(reportId string, authString string) (err error)
	GetTemplatePreview(id string, authString string) (data []byte, headerContentType string, headerFileExtension string, err error)
}

// TemplateAuthoring is what a driver needs to offer for templates to be written
// through this service. Every call runs with the token of the caller, but all own
// templates share one folder, so what a caller may touch is decided by this service
// against permissions-v2 and no longer by the report engine.
type TemplateAuthoring interface {
	FindFolderShortId(name string, authString string) (string, error)
	// FindTemplateFolderShortIds returns the folder called name and every folder below
	// it. Own templates of earlier versions lie in a subfolder per group, so a listing
	// that looked at the folder alone would lose them.
	FindTemplateFolderShortIds(name string, authString string) (root string, all []string, err error)
	// TemplateFolderShortId returns the folder a template lies in, which is what tells
	// an own template from a standard one.
	TemplateFolderShortId(id string, authString string) (string, error)
	// TemplateIdsByName returns the ids of the templates called name in one of the
	// given folders. The engine resolves the template of a report by name, so that is
	// the set a run has to be checked against.
	TemplateIdsByName(name string, folderShortIds []string, authString string) ([]string, error)
	CreateTemplate(folderShortId string, input lib.TemplateInput, authString string) (lib.Template, error)
	UpdateTemplate(id string, input lib.TemplateInput, authString string) (lib.Template, error)
	DeleteTemplate(id string, authString string) error
	GetTemplateSource(id string, authString string) (lib.TemplateSource, error)
	RenderInline(render lib.PreviewRender, data map[string]interface{}, authString string) (content []byte, contentType string, err error)
}
