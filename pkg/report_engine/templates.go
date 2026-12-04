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
	"slices"
	"strings"

	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/util"
	"github.com/SENERGY-Platform/service-commons/pkg/jwt"
)

// ErrTemplateAuthoringUnavailable means the configured driver cannot write templates.
var ErrTemplateAuthoringUnavailable = errors.New("the report engine driver cannot write templates")

// ErrPreviewData wraps a failure to resolve the data of a preview, such as a figures
// query the caller may not read. Its message is meant for the author.
var ErrPreviewData = errors.New("could not collect the preview data")

func (r *Client) templateDriver() (TemplateAuthoring, error) {
	driver, ok := r.Driver.(TemplateAuthoring)
	if !ok {
		return nil, ErrTemplateAuthoringUnavailable
	}
	return driver, nil
}

// templatesSeparated reports whether own templates can exist at all, which is what
// makes the permissions of this service decide who may read a template. Only the
// template folder decides that, and not TemplateConfig.Enabled: a template written
// earlier stays own and stays separated after TEMPLATE_AUTHOR_ROLE is cleared to stop
// further writing. Whether writing is allowed is the separate question Enabled answers.
func (r *Client) templatesSeparated() (TemplateAuthoring, bool) {
	if r.Config == nil || r.Config.Templates.Folder == "" {
		return nil, false
	}
	driver, err := r.templateDriver()
	if err != nil {
		return nil, false
	}
	return driver, true
}

// ownTemplateFolders is the template folder itself and every folder below it. Every
// failure is passed on, a folder that cannot be listed included: without the folder an
// own template cannot be told from a standard one, and a template that passed as a
// standard one would be readable by everyone.
func (r *Client) ownTemplateFolders(driver TemplateAuthoring, authString string) (root string, all []string, err error) {
	return driver.FindTemplateFolderShortIds(r.Config.Templates.Folder, authString)
}

// templatePlacement says where a template lies, which decides who keeps the authors
// apart for it.
type templatePlacement int

const (
	// templateStandard is a template outside the template folder, delivered with the
	// platform and readable by everyone.
	templateStandard templatePlacement = iota
	// templateInRoot is a template in the template folder itself. It was written
	// through this service, so permissions-v2 decides who may read and change it.
	templateInRoot
	// templateLegacy is a template in a subfolder of the template folder. It comes
	// from the group folder model, where jsreport keeps the groups apart through the
	// folder rights, and it carries no owner this service could have guessed, so that
	// separation stays the only one it has.
	templateLegacy
)

// own reports whether the template was written by an author rather than delivered.
func (p templatePlacement) own() bool { return p != templateStandard }

// placementIn places a template by the folder it lies in.
func placementIn(folderShortId string, root string, all []string) templatePlacement {
	if folderShortId == "" {
		return templateStandard
	}
	if folderShortId == root {
		return templateInRoot
	}
	if slices.Contains(all, folderShortId) {
		return templateLegacy
	}
	return templateStandard
}

// placementOfFolder places a template whose folder is already known.
func (r *Client) placementOfFolder(folderShortId string, authString string) (templatePlacement, error) {
	driver, separated := r.templatesSeparated()
	if !separated {
		return templateStandard, nil
	}
	root, all, err := r.ownTemplateFolders(driver, authString)
	if err != nil {
		return templateStandard, err
	}
	return placementIn(folderShortId, root, all), nil
}

// placementOfTemplate places a stored template by its id.
func (r *Client) placementOfTemplate(driver TemplateAuthoring, id string, authString string) (templatePlacement, error) {
	folder, err := driver.TemplateFolderShortId(id, authString)
	if err != nil {
		return templateStandard, err
	}
	return r.placementOfFolder(folder, authString)
}

// GetTemplates lists the standard templates, the templates of the template folder
// itself the caller may read and those from its subfolders, and says which of them
// the caller may administrate.
func (r *Client) GetTemplates(authTokenString string) (templates []lib.Template, err error) {
	templates, err = r.Driver.GetTemplates(authTokenString)
	if err != nil {
		return nil, err
	}
	return r.filterTemplates(templates, authTokenString)
}

// filterTemplates drops the templates in the template folder itself that the caller
// may not read. A failure to place the templates, or to read the permissions, removes
// the whole answer: those templates share one folder that every author may read, so a
// template that passed as a standard one would be readable by everyone. A template
// from a subfolder stays, with jsreport having decided through the folder rights that
// the caller sees it at all.
func (r *Client) filterTemplates(templates []lib.Template, authString string) ([]lib.Template, error) {
	driver, separated := r.templatesSeparated()
	if !separated {
		return templates, nil
	}
	root, all, err := r.ownTemplateFolders(driver, authString)
	if err != nil {
		return nil, err
	}
	placements := make([]templatePlacement, len(templates))
	var rootIds []string
	for i := range templates {
		placements[i] = placementIn(templates[i].FolderShortId, root, all)
		templates[i].Own = placements[i].own()
		if placements[i] == templateInRoot {
			rootIds = append(rootIds, templates[i].Id)
		}
	}
	readable := map[string]bool{}
	administrable := map[string]bool{}
	if len(rootIds) > 0 {
		if readable, err = r.accessibleIds(TemplatesTopic, permV2.Read, authString); err != nil {
			return nil, err
		}
		if administrable, err = r.permittedAmong(TemplatesTopic, rootIds, permV2.Administrate, authString); err != nil {
			return nil, err
		}
	}
	result := make([]lib.Template, 0, len(templates))
	for i, template := range templates {
		if placements[i] == templateInRoot && !readable[template.Id] {
			continue
		}
		// In the group model the group that may read a template may change it too,
		// and jsreport still enforces exactly that.
		template.MayAdministrate = placements[i] == templateLegacy || administrable[template.Id]
		result = append(result, template)
	}
	return result, nil
}

// assertTemplateReadable refuses a template in the template folder itself that the
// caller may not read. Every path that reads a template by its id goes through here,
// because jsreport no longer keeps the authors of those apart: they share one folder.
func (r *Client) assertTemplateReadable(id string, authString string) error {
	driver, separated := r.templatesSeparated()
	if !separated {
		return nil
	}
	placement, err := r.placementOfTemplate(driver, id, authString)
	if err != nil || placement != templateInRoot {
		return err
	}
	return r.checkPermission(TemplatesTopic, id, permV2.Read, authString)
}

// assertReportTemplateReadable refuses to render a report from a template of the
// template folder itself that the caller may not read. The engine resolves the
// template by its name, so the name decides and not the id the report carries. Only
// the folder itself is asked: for a template from a subfolder jsreport answers the
// caller's token the way it always has.
func (r *Client) assertReportTemplateReadable(templateName string, authString string) error {
	driver, separated := r.templatesSeparated()
	if !separated || strings.TrimSpace(templateName) == "" {
		return nil
	}
	root, _, err := r.ownTemplateFolders(driver, authString)
	if err != nil {
		return err
	}
	ids, err := driver.TemplateIdsByName(templateName, []string{root}, authString)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = r.checkPermission(TemplatesTopic, id, permV2.Read, authString); err != nil {
			return err
		}
	}
	return nil
}

// GetTemplateById reads a template and says what the caller may do with it.
func (r *Client) GetTemplateById(id string, authString string) (template lib.Template, err error) {
	template, err = r.Driver.GetTemplateById(id, authString)
	if err != nil {
		return lib.Template{}, err
	}
	placement, err := r.placementOfFolder(template.FolderShortId, authString)
	if err != nil {
		return lib.Template{}, err
	}
	if placement == templateStandard {
		return template, nil
	}
	template.Own = true
	if placement == templateLegacy {
		// jsreport answered with it, so the group may read it, and in the group model
		// the same group could change it.
		template.MayAdministrate = true
		return template, nil
	}
	if err = r.checkPermission(TemplatesTopic, id, permV2.Read, authString); err != nil {
		return lib.Template{}, err
	}
	administrate, err := r.hasPermission(TemplatesTopic, id, permV2.Administrate, authString)
	if err != nil {
		return lib.Template{}, err
	}
	template.MayAdministrate = administrate
	return template, nil
}

// GetTemplatePreviewById renders a stored template with its sample data. An own
// template is rendered only for a caller who may read it.
func (r *Client) GetTemplatePreviewById(id string, authString string) (content []byte, contentType string, fileTypeExtension string, err error) {
	if err = r.assertTemplateReadable(id, authString); err != nil {
		return nil, "", "", err
	}
	return r.Driver.GetTemplatePreview(id, authString)
}

// CreateTemplate creates a template in the template folder and makes its author the
// owner. The template is written first because jsreport assigns its id; until the
// permissions are written nobody can read it, and a template whose permissions could
// not be written is removed again.
func (r *Client) CreateTemplate(input lib.TemplateInput, authString string) (lib.Template, error) {
	driver, err := r.templateDriver()
	if err != nil {
		return lib.Template{}, err
	}
	if r.Permissions == nil {
		return lib.Template{}, errNoPermissions
	}
	claims, err := jwt.Parse(authString)
	if err != nil {
		return lib.Template{}, fmt.Errorf("%w: %w", lib.ErrUnauthorized, err)
	}
	userId := claims.GetUserId()
	if userId == "" {
		return lib.Template{}, fmt.Errorf("%w: the token names no user", lib.ErrUnauthorized)
	}
	folder, err := driver.FindFolderShortId(r.Config.Templates.Folder, authString)
	if err != nil {
		return lib.Template{}, err
	}
	template, err := driver.CreateTemplate(folder, input, authString)
	if err != nil {
		return lib.Template{}, err
	}
	_, permErr, code := r.Permissions.SetPermission(permV2.InternalAdminToken, TemplatesTopic, template.Id, ownerPermissions(userId))
	if permErr != nil {
		failed := permissionError("set the permissions of template "+template.Id, permErr, code)
		if deleteErr := driver.DeleteTemplate(template.Id, authString); deleteErr != nil {
			util.Logger.Error("template without permissions could not be removed", "error", deleteErr, "template_id", template.Id)
			return lib.Template{}, fmt.Errorf("%w (and the template was not removed: %v)", failed, deleteErr)
		}
		return lib.Template{}, failed
	}
	template.Own = true
	template.MayAdministrate = true
	return template, nil
}

// UpdateTemplate replaces a template and its sample data. In the template folder
// itself only a caller who may write the template may change it. A template from a
// subfolder is left to jsreport, which runs the change under the caller's token and
// grants it through the folder rights of the group, and one outside the folder is
// none of this service's business.
func (r *Client) UpdateTemplate(id string, input lib.TemplateInput, authString string) (lib.Template, error) {
	driver, err := r.templateDriver()
	if err != nil {
		return lib.Template{}, err
	}
	placement, err := r.placementOfTemplate(driver, id, authString)
	if err != nil {
		return lib.Template{}, err
	}
	if placement == templateStandard {
		return lib.Template{}, fmt.Errorf("%w: template %s", lib.ErrOutsideTemplateFolder, id)
	}
	if placement == templateInRoot {
		if err = r.checkPermission(TemplatesTopic, id, permV2.Write, authString); err != nil {
			return lib.Template{}, err
		}
	}
	template, err := driver.UpdateTemplate(id, input, authString)
	if err != nil {
		return lib.Template{}, err
	}
	template.Own = true
	template.MayAdministrate = true
	if placement == templateInRoot {
		if template.MayAdministrate, err = r.hasPermission(TemplatesTopic, id, permV2.Administrate, authString); err != nil {
			return lib.Template{}, err
		}
	}
	return template, nil
}

// DeleteTemplate removes a template, its sample data and its permissions. The rights
// are read like in UpdateTemplate, and a template from a subfolder has no permission
// entry to remove.
func (r *Client) DeleteTemplate(id string, authString string) error {
	driver, err := r.templateDriver()
	if err != nil {
		return err
	}
	placement, err := r.placementOfTemplate(driver, id, authString)
	if err != nil {
		return err
	}
	if placement == templateStandard {
		return fmt.Errorf("%w: template %s", lib.ErrOutsideTemplateFolder, id)
	}
	if placement == templateInRoot {
		if err = r.checkPermission(TemplatesTopic, id, permV2.Administrate, authString); err != nil {
			return err
		}
	}
	if err = driver.DeleteTemplate(id, authString); err != nil {
		return err
	}
	if placement != templateInRoot {
		return nil
	}
	// The template is gone either way, so a permission entry left behind goes to the
	// log and not to the caller, who cannot act on it.
	if removeErr, code := r.Permissions.RemoveResource(permV2.InternalAdminToken, TemplatesTopic, id); removeErr != nil {
		util.Logger.Error("template deleted, its permissions were not removed", "error", removeErr, "code", code, "template_id", id)
	}
	return nil
}

// PreviewTemplate renders a draft or a stored template with the data of a report
// model, resolved like a real run, and stores nothing. By default the result is a
// PNG, with asFile it is the file of the template's own recipe.
func (r *Client) PreviewTemplate(request lib.TemplatePreviewRequest, asFile bool, authString string) (content []byte, contentType string, err error) {
	driver, err := r.templateDriver()
	if err != nil {
		return nil, "", err
	}
	var source lib.TemplateSource
	if request.TemplateId != "" {
		if err = r.assertTemplateReadable(request.TemplateId, authString); err != nil {
			return nil, "", err
		}
		if source, err = driver.GetTemplateSource(request.TemplateId, authString); err != nil {
			return nil, "", err
		}
	} else if request.Template != nil {
		source = lib.TemplateSource{Recipe: request.Template.Recipe, Content: request.Template.Content, Helpers: request.Template.Helpers}
	} else {
		return nil, "", fmt.Errorf("%w: neither a template nor a templateId", lib.ErrRejected)
	}
	data, err := r.setReportFileData(request.Data, authString, "preview")
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrPreviewData, err)
	}
	return driver.RenderInline(lib.PreviewRender{TemplateSource: source, Image: !asFile}, data, authString)
}
