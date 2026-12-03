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

package jsreport

type TemplateResponse struct {
	Context   string     `json:"@odata.context,omitempty"`
	Templates []Template `json:"value,omitempty"`
}

type Template struct {
	Name             string  `json:"name,omitempty"`
	Id               string  `json:"_id,omitempty"`
	Recipe           string  `json:"recipe,omitempty"`
	Engine           string  `json:"engine,omitempty"`
	ShortId          string  `json:"shortid,omitempty"`
	Data             ShortId `json:"data,omitempty"`
	Folder           ShortId `json:"folder,omitempty"`
	Content          string  `json:"content,omitempty"`
	Helpers          string  `json:"helpers,omitempty"`
	CreationDate     string  `json:"creationDate,omitempty"`
	ModificationDate string  `json:"modificationDate,omitempty"`
}

type TemplateOptions struct {
	Reports Reports `json:"reports,omitempty"`
}

type Reports struct {
	Save       bool   `json:"save,omitempty"`
	ReportName string `json:"reportName,omitempty"`
}

type DataResponse struct {
	Context string `json:"@odata.context,omitempty"`
	Data    []Data `json:"value,omitempty"`
}

type Data struct {
	Name     string  `json:"name,omitempty"`
	Id       string  `json:"_id,omitempty"`
	ShortId  string  `json:"shortid,omitempty"`
	DataJSON string  `json:"dataJson,omitempty"`
	Folder   ShortId `json:"folder,omitempty"`
}

type NamedEntityResponse struct {
	Entities []NamedEntity `json:"value,omitempty"`
}

type NamedEntity struct {
	Name string `json:"name,omitempty"`
	Id   string `json:"_id,omitempty"`
}

type FolderResponse struct {
	Folders []Folder `json:"value,omitempty"`
}

type Folder struct {
	Name    string  `json:"name,omitempty"`
	ShortId string  `json:"shortid,omitempty"`
	Parent  ShortId `json:"folder,omitempty"`
}

type ShortId struct {
	ShortId string `json:"shortid,omitempty"`
}

type ErrorResponse struct {
	Message string               `json:"message,omitempty"`
	Error   ErrorResponseDetails `json:"error,omitempty"`
}

type ErrorResponseDetails struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Stack   string `json:"stack,omitempty"`
}

type AssetResponse struct {
	Assets []Asset `json:"value,omitempty"`
}

type Asset struct {
	Name   string  `json:"name,omitempty"`
	Id     string  `json:"_id,omitempty"`
	Folder ShortId `json:"folder,omitempty"`
	// Content is base64, as jsreport delivers the Edm.Binary property of an asset.
	Content string `json:"content,omitempty"`
}
