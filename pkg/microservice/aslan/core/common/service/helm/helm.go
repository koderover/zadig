/*
Copyright 2021 The KodeRover Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package helm

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"time"

	"go.uber.org/zap"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/yaml"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	templatemodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models/template"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb/template"
	fsservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/fs"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/repository"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/cache"
	"github.com/koderover/zadig/v2/pkg/tool/crypto"
	helmtool "github.com/koderover/zadig/v2/pkg/tool/helmclient"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/koderover/zadig/v2/pkg/tool/mongo"
	"github.com/koderover/zadig/v2/pkg/util/converter"
	"github.com/pkg/errors"
)

const (
	UpdateHelmEnvLockKey = "UpdateHelmEnv"
)

func ListHelmRepos(encryptedKey string, log *zap.SugaredLogger) ([]*commonmodels.HelmRepo, error) {
	aesKey, err := commonutil.GetAesKeyFromEncryptedKey(encryptedKey, log)
	if err != nil {
		log.Errorf("ListHelmRepos GetAesKeyFromEncryptedKey err:%v", err)
		return nil, err
	}
	helmRepos, err := commonrepo.NewHelmRepoColl().List()
	if err != nil {
		log.Errorf("ListHelmRepos err:%v", err)
		return []*commonmodels.HelmRepo{}, nil
	}
	for _, helmRepo := range helmRepos {
		helmRepo.Password, err = crypto.AesEncryptByKey(helmRepo.Password, aesKey.PlainText)
		if err != nil {
			log.Errorf("ListHelmRepos AesEncryptByKey err:%v", err)
			return nil, err
		}
	}
	return helmRepos, nil
}

func ListHelmReposByProject(projectName string, log *zap.SugaredLogger) ([]*commonmodels.HelmRepo, error) {
	helmRepos, err := commonrepo.NewHelmRepoColl().ListByProject(projectName)
	if err != nil {
		log.Errorf("ListHelmRepos err:%v", err)
		return []*commonmodels.HelmRepo{}, nil
	}
	for _, helmRepo := range helmRepos {
		helmRepo.Password = ""
		helmRepo.Projects = nil
	}
	return helmRepos, nil
}

func ListHelmReposPublic() ([]*commonmodels.HelmRepo, error) {
	return commonrepo.NewHelmRepoColl().List()
}

func SaveAndUploadService(projectName, serviceName string, copies []string, fileTree fs.FS, isProduction bool) error {
	var localBase, s3Base string
	if !isProduction {
		localBase = config.LocalTestServicePath(projectName, serviceName)
		s3Base = config.ObjectStorageTestServicePath(projectName, serviceName)
	} else {
		localBase = config.LocalProductionServicePath(projectName, serviceName)
		s3Base = config.ObjectStorageProductionServicePath(projectName, serviceName)
	}
	names := append([]string{serviceName}, copies...)
	return fsservice.SaveAndUploadFiles(fileTree, names, localBase, s3Base, log.SugaredLogger())
}

func CopyAndUploadService(projectName, serviceName, currentChartPath string, copies []string, isProduction bool) error {
	var localBase, s3Base string
	if !isProduction {
		localBase = config.LocalTestServicePath(projectName, serviceName)
		s3Base = config.ObjectStorageTestServicePath(projectName, serviceName)
	} else {
		localBase = config.LocalProductionServicePath(projectName, serviceName)
		s3Base = config.ObjectStorageProductionServicePath(projectName, serviceName)
	}
	names := append([]string{serviceName}, copies...)

	return fsservice.CopyAndUploadFiles(names, path.Join(localBase, serviceName), s3Base, localBase, currentChartPath, log.SugaredLogger())
}

// Update Service and ServiceDeployStrategy for a single service in environment
func UpdateServiceInEnv(product *commonmodels.Product, productSvc *commonmodels.ProductService, user string, operation config.EnvOperation, detail, clusterName string) error {
	session := mongo.Session()
	defer session.EndSession(context.TODO())

	err := mongo.StartTransaction(session)
	if err != nil {
		return err
	}

	product.LintServices()
	err = commonutil.CreateEnvServiceVersion(product, productSvc, user, operation, detail, clusterName, session, log.SugaredLogger())
	if err != nil {
		log.Errorf("failed to create helm service version, err: %v", err)
	}

	envLock := cache.NewRedisLock(fmt.Sprintf("%s:%s:%s", UpdateHelmEnvLockKey, product.ProductName, product.EnvName))
	envLock.Lock()
	defer envLock.Unlock()

	productColl := commonrepo.NewProductCollWithSession(session)
	newProductInfo, err := productColl.Find(&commonrepo.ProductFindOptions{Name: product.ProductName, EnvName: product.EnvName})
	if err != nil {
		mongo.AbortTransaction(session)
		return errors.Wrapf(err, "failed to find product %s", product.ProductName)
	}

	newProductInfo.LintServices()
	productSvcMap := newProductInfo.GetServiceMap()
	productChartSvcMap := newProductInfo.GetChartServiceMap()
	if productSvc.FromZadig() {
		productSvcMap[productSvc.ServiceName] = productSvc
		productSvcMap[productSvc.ServiceName].UpdateTime = time.Now().Unix()
		delete(productChartSvcMap, productSvc.ReleaseName)
	} else {
		productChartSvcMap[productSvc.ReleaseName] = productSvc
		productChartSvcMap[productSvc.ReleaseName].UpdateTime = time.Now().Unix()
		for _, svc := range productSvcMap {
			if svc.ReleaseName == productSvc.ReleaseName {
				delete(productSvcMap, svc.ServiceName)
				break
			}
		}
	}

	templateProduct, err := template.NewProductCollWithSess(session).Find(product.ProductName)
	if err != nil {
		mongo.AbortTransaction(session)
		return errors.Wrapf(err, "failed to find template product %s", product.ProductName)
	}

	newProductInfo.Services = [][]*commonmodels.ProductService{}
	serviceOrchestration := templateProduct.Services
	if product.Production {
		serviceOrchestration = templateProduct.ProductionServices
	}

	for i, svcGroup := range serviceOrchestration {
		// init slice
		if len(newProductInfo.Services) >= i {
			newProductInfo.Services = append(newProductInfo.Services, []*commonmodels.ProductService{})
		}

		// set services in order
		for _, svc := range svcGroup {
			// if svc exists in productSvcMap
			if productSvcMap[svc] != nil {
				newProductInfo.Services[i] = append(newProductInfo.Services[i], productSvcMap[svc])
			}
		}
	}
	// append chart services to the last group
	for _, service := range productChartSvcMap {
		newProductInfo.Services[len(newProductInfo.Services)-1] = append(newProductInfo.Services[len(newProductInfo.Services)-1], service)
	}

	if productSvc.DeployStrategy == setting.ServiceDeployStrategyDeploy {
		if productSvc.FromZadig() {
			newProductInfo.ServiceDeployStrategy = commonutil.SetServiceDeployStrategyDepoly(newProductInfo.ServiceDeployStrategy, productSvc.ServiceName)
		} else {
			newProductInfo.ServiceDeployStrategy = commonutil.SetChartServiceDeployStrategyDepoly(newProductInfo.ServiceDeployStrategy, productSvc.ReleaseName)
		}
	} else if productSvc.DeployStrategy == setting.ServiceDeployStrategyImport {
		if productSvc.FromZadig() {
			newProductInfo.ServiceDeployStrategy = commonutil.SetServiceDeployStrategyImport(newProductInfo.ServiceDeployStrategy, productSvc.ServiceName)
		} else {
			newProductInfo.ServiceDeployStrategy = commonutil.SetChartServiceDeployStrategyImport(newProductInfo.ServiceDeployStrategy, productSvc.ReleaseName)
		}
	} else if productSvc.DeployStrategy == setting.ServiceDeployStrategyDraft {
		if productSvc.FromZadig() {
			newProductInfo.ServiceDeployStrategy = commonutil.SetServiceDeployStrategyDraft(newProductInfo.ServiceDeployStrategy, productSvc.ServiceName)
		} else {
			newProductInfo.ServiceDeployStrategy = commonutil.SetChartServiceDeployStrategyDraft(newProductInfo.ServiceDeployStrategy, productSvc.ReleaseName)
		}
	}

	newProductInfo.UpdateBy = user
	if err = productColl.Update(newProductInfo); err != nil {
		log.Errorf("update product %s error: %s", newProductInfo.ProductName, err.Error())
		mongo.AbortTransaction(session)
		return fmt.Errorf("failed to update product info, name %s", newProductInfo.ProductName)
	}

	return mongo.CommitTransaction(session)
}

// Update all services in environment
func UpdateAllServicesInEnv(productName, envName string, services [][]*models.ProductService, production bool, updateBy string) error {
	session := mongo.Session()
	defer session.EndSession(context.TODO())

	err := mongo.StartTransaction(session)
	if err != nil {
		return err
	}

	productColl := commonrepo.NewProductCollWithSession(session)

	envLock := cache.NewRedisLock(fmt.Sprintf("%s:%s:%s", UpdateHelmEnvLockKey, productName, envName))
	envLock.Lock()
	defer envLock.Unlock()

	templateProduct, err := template.NewProductCollWithSess(session).Find(productName)
	if err != nil {
		mongo.AbortTransaction(session)
		return errors.Wrapf(err, "failed to find template product %s", productName)
	}

	serviceOrchestration := templateProduct.Services
	if production {
		serviceOrchestration = templateProduct.ProductionServices
	}

	dummyEnv := &commonmodels.Product{
		Services: services,
	}
	dummyEnv.LintServices()
	productSvcMap := dummyEnv.GetServiceMap()
	productChartSvcMap := dummyEnv.GetChartServiceMap()

	newServices := [][]*commonmodels.ProductService{}
	for i, svcGroup := range serviceOrchestration {
		// init slice
		if len(newServices) >= i {
			newServices = append(newServices, []*commonmodels.ProductService{})
		}

		// set services in order
		for _, svc := range svcGroup {
			// if svc exists in productSvcMap
			if productSvcMap[svc] != nil {
				productSvcMap[svc].UpdateTime = time.Now().Unix()
				newServices[i] = append(newServices[i], productSvcMap[svc])
			}
		}
	}
	// append chart services to the last group
	if len(newServices) == 0 && len(productChartSvcMap) > 0 {
		newServices = append(newServices, []*commonmodels.ProductService{})
	}
	for _, service := range productChartSvcMap {
		service.UpdateTime = time.Now().Unix()
		newServices[len(newServices)-1] = append(newServices[len(newServices)-1], service)
	}

	if err = productColl.UpdateAllServices(productName, envName, newServices, updateBy); err != nil {
		err = fmt.Errorf("failed to update %s/%s product services, err %s", productName, envName, err)
		mongo.AbortTransaction(session)
		log.Error(err)
		return err
	}

	return mongo.CommitTransaction(session)
}

// Update a services group in environment
func UpdateServicesGroupInEnv(productName, envName string, index int, group []*models.ProductService, production bool, updateBy string) error {
	session := mongo.Session()
	defer session.EndSession(context.TODO())

	err := mongo.StartTransaction(session)
	if err != nil {
		return err
	}

	productColl := commonrepo.NewProductCollWithSession(session)

	envLock := cache.NewRedisLock(fmt.Sprintf("%s:%s:%s", UpdateHelmEnvLockKey, productName, envName))
	envLock.Lock()
	defer envLock.Unlock()

	templateProduct, err := template.NewProductCollWithSess(session).Find(productName)
	if err != nil {
		mongo.AbortTransaction(session)
		return errors.Wrapf(err, "failed to find template product %s", productName)
	}

	serviceOrchestration := templateProduct.Services
	if production {
		serviceOrchestration = templateProduct.ProductionServices
	}

	dummyEnv := &commonmodels.Product{
		Services: [][]*commonmodels.ProductService{group},
	}
	dummyEnv.LintServices()
	productSvcMap := dummyEnv.GetServiceMap()
	productChartSvcMap := dummyEnv.GetChartServiceMap()

	newGroup := []*commonmodels.ProductService{}
	for _, svcGroup := range serviceOrchestration {
		// set services in order
		for _, svc := range svcGroup {
			// if svc exists in productSvcMap
			if productSvcMap[svc] != nil {
				productSvcMap[svc].UpdateTime = time.Now().Unix()
				newGroup = append(newGroup, productSvcMap[svc])
				delete(productSvcMap, svc)
			}
		}
	}
	// Orchestration controls order, not membership. Preserve unlisted services.
	for _, service := range productSvcMap {
		service.UpdateTime = time.Now().Unix()
		newGroup = append(newGroup, service)
	}
	// append chart services to the last group
	for _, service := range productChartSvcMap {
		service.UpdateTime = time.Now().Unix()
		newGroup = append(newGroup, service)
	}

	newProductInfo, err := productColl.Find(&commonrepo.ProductFindOptions{
		Name:       productName,
		EnvName:    envName,
		Production: &production,
	})
	if err != nil {
		mongo.AbortTransaction(session)
		return errors.Wrapf(err, "failed to find environment %s/%s", productName, envName)
	}

	envSvcMap := newProductInfo.GetServiceMap()
	for i, svc := range newGroup {
		envSvc := envSvcMap[svc.ServiceName]
		if envSvc != nil {
			if envSvc.UpdateTime > svc.UpdateTime {
				newGroup[i] = envSvc
				log.Warnf("service %s in environment %s/%s is newer than the service in update request, ignore the update", svc.ServiceName, productName, envName)
			}
		}
	}

	if err = productColl.UpdateServicesGroup(productName, envName, index, newGroup, updateBy); err != nil {
		err = fmt.Errorf("failed to update %s/%s product services, err %s", productName, envName, err)
		mongo.AbortTransaction(session)
		log.Error(err)
		return err
	}

	return mongo.CommitTransaction(session)
}

// updateEnvServices reads the latest environment under the env lock, lets
// mutate change its services and writes them back.
func updateEnvServices(productName, envName string, production bool, updateBy string, mutate func(env *commonmodels.Product, orchestration [][]string)) error {
	session := mongo.Session()
	defer session.EndSession(context.TODO())

	err := mongo.StartTransaction(session)
	if err != nil {
		return err
	}

	productColl := commonrepo.NewProductCollWithSession(session)

	envLock := cache.NewRedisLock(fmt.Sprintf("%s:%s:%s", UpdateHelmEnvLockKey, productName, envName))
	envLock.Lock()
	defer envLock.Unlock()

	templateProduct, err := template.NewProductCollWithSess(session).Find(productName)
	if err != nil {
		mongo.AbortTransaction(session)
		return errors.Wrapf(err, "failed to find template product %s", productName)
	}
	orchestration := templateProduct.Services
	if production {
		orchestration = templateProduct.ProductionServices
	}

	env, err := productColl.Find(&commonrepo.ProductFindOptions{
		Name:       productName,
		EnvName:    envName,
		Production: &production,
	})
	if err != nil {
		mongo.AbortTransaction(session)
		return errors.Wrapf(err, "failed to find environment %s/%s", productName, envName)
	}

	mutate(env, orchestration)

	if err = productColl.UpdateAllServices(productName, envName, env.Services, updateBy); err != nil {
		err = fmt.Errorf("failed to update %s/%s product services, err %s", productName, envName, err)
		mongo.AbortTransaction(session)
		log.Error(err)
		return err
	}

	return mongo.CommitTransaction(session)
}

// MergeServicesInEnv writes group index of an operation into the latest env
// record. Services in group are placed into group index in orchestration order,
// but only the handled ones replace the stored record. Services not in group
// stay where they are, so a stale snapshot cannot drop services added
// concurrently.
func MergeServicesInEnv(productName, envName string, index int, group, handled []*commonmodels.ProductService, production bool, updateBy string) error {
	if len(group) == 0 && len(handled) == 0 {
		return nil
	}
	return updateEnvServices(productName, envName, production, updateBy, func(env *commonmodels.Product, orchestration [][]string) {
		env.Services = mergeServicesIntoGroups(env.Services, index, group, handled, orchestration, time.Now().Unix())
	})
}

// RemoveServicesFromEnv removes the given Zadig services from the environment.
func RemoveServicesFromEnv(productName, envName string, production bool, serviceNames []string, updateBy string) error {
	if len(serviceNames) == 0 {
		return nil
	}
	svcSet := sets.NewString(serviceNames...)
	return updateEnvServices(productName, envName, production, updateBy, func(env *commonmodels.Product, _ [][]string) {
		for gi, group := range env.Services {
			kept := make([]*commonmodels.ProductService, 0, len(group))
			for _, svc := range group {
				if svc.FromZadig() && svcSet.Has(svc.ServiceName) {
					continue
				}
				kept = append(kept, svc)
			}
			env.Services[gi] = kept
		}
	})
}

// mergeServicesIntoGroups moves the services of group into group index and
// sorts it by orchestration. Handled services replace the stored record or are
// added; the others keep the stored record and are skipped if no longer stored.
// A record of another service that owns the same release is dropped in the
// same write, since a release belongs to one service.
func mergeServicesIntoGroups(groups [][]*commonmodels.ProductService, index int, group, handled []*commonmodels.ProductService, orchestration [][]string, now int64) [][]*commonmodels.ProductService {
	for len(groups) <= index {
		groups = append(groups, []*commonmodels.ProductService{})
	}
	handledSet := make(map[*commonmodels.ProductService]bool, len(handled))
	for _, svc := range handled {
		handledSet[svc] = true
	}
	for _, svc := range handled {
		if !containsService(group, svc) {
			group = append(group, svc)
		}
	}

	for _, svc := range group {
		record := svc
		if handledSet[svc] {
			svc.UpdateTime = now
			groups = dropReleaseOwners(groups, svc)
		}
		if gi, si := findEnvService(groups, svc); gi >= 0 {
			if !handledSet[svc] {
				record = groups[gi][si]
			}
			groups[gi] = append(groups[gi][:si], groups[gi][si+1:]...)
		} else if !handledSet[svc] {
			continue
		}
		groups[index] = append(groups[index], record)
	}
	sortServiceGroup(groups[index], orchestration)
	return groups
}

func containsService(group []*commonmodels.ProductService, target *commonmodels.ProductService) bool {
	for _, svc := range group {
		if svc == target {
			return true
		}
	}
	return false
}

func isSameEnvService(a, b *commonmodels.ProductService) bool {
	if a.FromZadig() != b.FromZadig() {
		return false
	}
	if a.FromZadig() {
		return a.ServiceName == b.ServiceName
	}
	return a.ReleaseName == b.ReleaseName
}

// dropReleaseOwners removes other services that own the release of target.
func dropReleaseOwners(groups [][]*commonmodels.ProductService, target *commonmodels.ProductService) [][]*commonmodels.ProductService {
	if target.ReleaseName == "" {
		return groups
	}
	for gi, group := range groups {
		kept := make([]*commonmodels.ProductService, 0, len(group))
		for _, svc := range group {
			if svc.ReleaseName == target.ReleaseName && !isSameEnvService(svc, target) {
				continue
			}
			kept = append(kept, svc)
		}
		groups[gi] = kept
	}
	return groups
}

// findEnvService matches Zadig services by name and chart services by release.
func findEnvService(groups [][]*commonmodels.ProductService, target *commonmodels.ProductService) (int, int) {
	for gi, group := range groups {
		for si, svc := range group {
			if isSameEnvService(svc, target) {
				return gi, si
			}
		}
	}
	return -1, -1
}

// sortServiceGroup orders a group by the project orchestration: listed services
// first, then unlisted Zadig services, then chart services.
func sortServiceGroup(group []*commonmodels.ProductService, orchestration [][]string) {
	order := make(map[string]int)
	for _, svcGroup := range orchestration {
		for _, svc := range svcGroup {
			if _, ok := order[svc]; !ok {
				order[svc] = len(order)
			}
		}
	}
	rank := func(svc *commonmodels.ProductService) int {
		if !svc.FromZadig() {
			return len(order) + 1
		}
		if i, ok := order[svc.ServiceName]; ok {
			return i
		}
		return len(order)
	}
	sort.SliceStable(group, func(i, j int) bool {
		return rank(group[i]) < rank(group[j])
	})
}

type HelmDeployService struct {
}

func NewHelmDeployService() *HelmDeployService {
	return &HelmDeployService{}
}

// MergeHelmContainers keeps existing environment images while adding or
// refreshing the containers parsed from the selected service revision.
func MergeHelmContainers(current, templates []*commonmodels.Container) []*commonmodels.Container {
	currentByKey := make(map[string]*commonmodels.Container, len(current))
	currentByName := make(map[string]*commonmodels.Container, len(current))
	for _, container := range current {
		if container == nil {
			continue
		}
		currentByKey[container.GetKey()] = container
		if currentByName[container.Name] == nil {
			currentByName[container.Name] = container
		}
	}

	for _, template := range templates {
		if template == nil {
			continue
		}

		if existing := currentByKey[template.GetKey()]; existing != nil {
			existing.ImagePath = template.ImagePath
			existing.Type = template.Type
			if existing.ImageName == "" {
				existing.ImageName = template.ImageName
			}
			continue
		}
		if existing := currentByName[template.Name]; existing != nil {
			template.Image = existing.Image
			if template.ImageName == "" {
				template.ImageName = existing.ImageName
			}
		}
		currentByKey[template.GetKey()] = template
		current = append(current, template)
	}
	return current
}

// GeneMergedValues generate values.yaml used to install or upgrade helm chart, like param in after option -f
// chartValues: default values from the selected chart, used only to resolve recorded images
// defaultValues: global values yaml
// productSvc: environment service, contains service's values yaml, override kvs and zadig recorded containers. And productSvc will be updated with correct image and values yaml in this function
// images: ovrride images, used to deploy image feature in workflow and update container image feature in environment
func (s *HelmDeployService) GenMergedValues(productSvc *commonmodels.ProductService, chartValues, defaultValues string, images []string) (string, error) {
	envValuesYaml := productSvc.GetServiceRender().GetOverrideYaml()
	overrideKVs := productSvc.GetServiceRender().OverrideValues

	imageMap := make(map[string]string)
	for _, image := range images {
		name := commonutil.ExtractImageName(image)
		imageMap[name] = image
	}

	valuesMap := make(map[string]interface{})
	err := yaml.Unmarshal([]byte(envValuesYaml), &valuesMap)
	if err != nil {
		return "", fmt.Errorf("Failed to unmarshall yaml, err %s", err)
	}

	flatValuesMap, err := converter.Flatten(valuesMap)
	if err != nil {
		return "", fmt.Errorf("failed to flatten values map, err: %s", err)
	}

	// 1. calc weather to add container image into values yaml
	mergedContainers := []*commonmodels.Container{}
	for _, container := range productSvc.Containers {
		if container.ImagePath == nil {
			return "", fmt.Errorf("failed to parse image for container:%s", container.Image)
		}

		// find corresponding image in values
		imageSearchRule := &templatemodels.ImageSearchingRule{
			Repo:      container.ImagePath.Repo,
			Namespace: container.ImagePath.Namespace,
			Image:     container.ImagePath.Image,
			Tag:       container.ImagePath.Tag,
		}
		pattern := imageSearchRule.GetSearchingPattern()
		imageUrl, err := commonutil.GeneImageURI(pattern, flatValuesMap)
		if err != nil {
			return "", fmt.Errorf("failed to get image url for container:%s", container.Image)
		}

		name := commonutil.ExtractImageName(imageUrl)

		if container.ImageName == name {
			// find corresponding image in values
			if imageMap[name] != "" {
				// if found image in images, and the images are from build job, we should override it
				container.Image = imageMap[name]
				mergedContainers = append(mergedContainers, container)
			}
		} else {
			// not found corresponding image in values
			// add container image into values
			if imageMap[container.ImageName] != "" {
				// if found image in images, and the images are from build job, we should override it
				container.Image = imageMap[container.ImageName]
			}
			mergedContainers = append(mergedContainers, container)
		}
	}

	// 2. replace image into values yaml
	serviceName := productSvc.ServiceName
	imageValuesMaps := make([]map[string]interface{}, 0)
	for _, mergedContainer := range mergedContainers {
		// prepare image replace info
		replaceValuesMap, err := commonutil.AssignImageData(mergedContainer.Image, commonutil.GetValidMatchData(mergedContainer.ImagePath))
		if err != nil {
			return "", fmt.Errorf("failed to pase image uri %s/%s, err %s", productSvc.ProductName, serviceName, err.Error())
		}
		imageValuesMaps = append(imageValuesMaps, replaceValuesMap)
	}

	replacedEnvValuesYaml, err := commonutil.ReplaceImage(envValuesYaml, imageValuesMaps...)
	if err != nil {
		return "", fmt.Errorf("failed to replace image uri %s/%s, err %s", productSvc.ProductName, serviceName, err.Error())

	}
	if replacedEnvValuesYaml == "" {
		return "", fmt.Errorf("failed to set new image uri into service's values.yaml %s/%s", productSvc.ProductName, serviceName)
	}
	productSvc.GetServiceRender().SetOverrideYaml(replacedEnvValuesYaml)

	// 3. merge override values and kvs into values yaml
	finalValuesYaml, err := helmtool.MergeOverrideValues("", defaultValues, replacedEnvValuesYaml, overrideKVs, nil)
	if err != nil {
		return "", fmt.Errorf("failed to merge override values, err: %s", err)
	}

	// 4. Resolve recorded images from the same defaults and overrides as Helm.
	// Keep chart defaults out of persisted overrides and the returned deployment values.
	fullValuesYaml, err := s.GeneFullValues(chartValues, finalValuesYaml)
	if err != nil {
		return "", err
	}
	valuesMap = make(map[string]interface{})
	err = yaml.Unmarshal([]byte(fullValuesYaml), &valuesMap)
	if err != nil {
		return "", fmt.Errorf("Failed to unmarshall yaml, err %s", err)
	}

	flatValuesMap, err = converter.Flatten(valuesMap)
	if err != nil {
		return "", fmt.Errorf("failed to flatten values map, err: %s", err)
	}
	for _, container := range productSvc.Containers {
		if container.ImagePath == nil {
			return "", fmt.Errorf("failed to parse image for container:%s", container.Image)
		}

		imageSearchRule := &templatemodels.ImageSearchingRule{
			Repo:      container.ImagePath.Repo,
			Namespace: container.ImagePath.Namespace,
			Image:     container.ImagePath.Image,
			Tag:       container.ImagePath.Tag,
		}
		pattern := imageSearchRule.GetSearchingPattern()
		imageUrl, err := commonutil.GeneImageURI(pattern, flatValuesMap)
		if err != nil {
			return "", fmt.Errorf("failed to get image url for container:%s", container.Image)
		}
		container.Image = imageUrl
	}

	return finalValuesYaml, nil
}

func (s *HelmDeployService) GeneFullValues(serviceValuesYaml, envValuesYaml string) (string, error) {
	finalValuesYaml, err := helmtool.MergeOverrideValues(serviceValuesYaml, "", envValuesYaml, "", nil)
	if err != nil {
		return "", fmt.Errorf("failed to merge override values, err: %s", err)
	}

	return finalValuesYaml, nil
}

// Generate new environment service base on updateServiceRevision
// Will merge template service's containers into environment service if updateServiceRevision is true
// return new environment service and template service
func (s *HelmDeployService) GenNewEnvService(prod *commonmodels.Product, serviceName string, updateServiceRevision bool) (*commonmodels.ProductService, *commonmodels.Service, error) {
	var err error
	tmplSvc := &commonmodels.Service{}
	prodSvc := prod.GetServiceMap()[serviceName]
	if !updateServiceRevision {
		if prodSvc == nil {
			return nil, nil, fmt.Errorf("service %s not found in env %s/%s", serviceName, prod.ProductName, prod.EnvName)
		}

		svcFindOption := &commonrepo.ServiceFindOption{
			ProductName: prod.ProductName,
			ServiceName: serviceName,
			Revision:    prodSvc.Revision,
		}
		tmplSvc, err = repository.QueryTemplateService(svcFindOption, prod.Production)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "failed to find service %s/%d in product %s", serviceName, svcFindOption.Revision, prod.ProductName)
		}
	} else {
		svcFindOption := &commonrepo.ServiceFindOption{
			ProductName: prod.ProductName,
			ServiceName: serviceName,
		}
		tmplSvc, err = repository.QueryTemplateService(svcFindOption, prod.Production)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "failed to find service %s/%d in product %s", serviceName, svcFindOption.Revision, prod.ProductName)
		}
	}

	// Service.Containers is no longer persisted in the template. Resolve the
	// selected service revision from service_module; when updateServiceRevision
	// is false, tmplSvc is pinned to the environment's current revision.
	tmplContainers, _, rerr := repository.ResolveServiceModules(context.Background(), tmplSvc.ProductName, tmplSvc.ServiceName, prod.Production, tmplSvc.Revision)
	if rerr != nil {
		return nil, nil, errors.Wrapf(rerr, "failed to resolve modules for %s/%s rev %d", tmplSvc.ProductName, tmplSvc.ServiceName, tmplSvc.Revision)
	}
	if prodSvc == nil {
		prodSvc = &commonmodels.ProductService{
			ServiceName: serviceName,
			ReleaseName: serviceName,
			ProductName: prod.ProductName,
			Type:        tmplSvc.Type,
			Revision:    tmplSvc.Revision,
			Containers:  tmplContainers,
		}
	} else {
		if updateServiceRevision {
			prodSvc.Revision = tmplSvc.Revision
		}

		prodSvc.Containers = MergeHelmContainers(prodSvc.Containers, tmplContainers)
	}
	return prodSvc, tmplSvc, nil
}
