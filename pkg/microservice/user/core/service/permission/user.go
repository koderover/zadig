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

package permission

import (
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/dexidp/dex/connector/ldap"
	ldapv3 "github.com/go-ldap/ldap/v3"
	"github.com/go-sql-driver/mysql"
	"github.com/golang-jwt/jwt"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	configbase "github.com/koderover/zadig/v2/pkg/config"
	aslanmongodb "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/collaboration/repository/mongodb"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/user/config"
	"github.com/koderover/zadig/v2/pkg/microservice/user/core/repository"
	"github.com/koderover/zadig/v2/pkg/microservice/user/core/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/user/core/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/microservice/user/core/repository/orm"
	"github.com/koderover/zadig/v2/pkg/microservice/user/core/service/login"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/plutusenterprise"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	zadigCache "github.com/koderover/zadig/v2/pkg/tool/cache"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/mail"
	"github.com/koderover/zadig/v2/pkg/types"
)

type User struct {
	Name     string `json:"name"`
	Password string `json:"password"`
	Email    string `json:"email"`
	Account  string `json:"account"`
	Phone    string `json:"phone,omitempty"`
}

type UpdateUserInfo struct {
	Name            string `json:"name,omitempty"`
	Email           string `json:"email,omitempty"`
	Phone           string `json:"phone,omitempty"`
	APITokenEnabled *bool  `json:"api_token_enabled,omitempty"`
}

type OpenAPIQueryArgs struct {
	PageNum      int      `json:"page_num,omitempty" form:"pageNum"`
	PageSize     int      `json:"page_size,omitempty" form:"pageSize"`
	Account      string   `json:"account,omitempty" form:"account"`
	IdentityType string   `json:"identity_type,omitempty" form:"identity_type"`
	Name         string   `json:"name,omitempty" form:"name"`
	Roles        []string `json:"roles,omitempty" form:"roles"`
	Project      string   `json:"projectName,omitempty" form:"projectName"`
	MFAEnabled   *bool    `json:"mfa_enabled,omitempty" form:"mfa_enabled"`
}

type QueryArgs struct {
	Name         string                  `json:"name,omitempty"`
	Account      string                  `json:"account,omitempty" form:"account"`
	Email        string                  `json:"email,omitempty"`
	Phone        string                  `json:"phone,omitempty"`
	IdentityType string                  `json:"identity_type,omitempty"`
	UIDs         []string                `json:"uids,omitempty"`
	PerPage      int                     `json:"per_page,omitempty" form:"perPage"`
	Page         int                     `json:"page,omitempty"  form:"page"`
	Roles        []string                `json:"roles,omitempty" form:"roles"`
	Project      string                  `json:"projectName,omitempty" form:"projectName"`
	OrderBy      setting.ListUserOrderBy `json:"order_by,omitempty" form:"order_by"`
	Order        setting.ListUserOrder   `json:"order,omitempty" form:"order"`
	MFAEnabled   *bool                   `json:"mfa_enabled,omitempty"`
}

const allIdentityTypes = "*"

type Password struct {
	Uid         string `json:"uid"`
	OldPassword string `json:"oldPassword"`
	NewPassword string `json:"newPassword"`
}

type ResetParams struct {
	Uid      string `json:"uid"`
	Password string `json:"password"`
}

type SyncUserInfo struct {
	Account      string `json:"account"`
	IdentityType string `json:"identityType"`
	Name         string `json:"name"`
	Email        string `json:"email"`
	Phone        string `json:"phone"`
}

type UserSetting struct {
	Theme        string `json:"theme"`
	LogBgColor   string `json:"log_bg_color"`
	LogFontColor string `json:"log_font_color"`
}

func SearchAndSyncUser(ldapId string, logger *zap.SugaredLogger) error {
	systemConfigClient := systemconfig.New()
	si, err := systemConfigClient.GetLDAPConnector(ldapId)
	if err != nil {
		logger.Errorf("SearchAndSyncUser GetLDAPConnector error, error msg:%s", err)
		return fmt.Errorf("SearchAndSyncUser GetLDAPConnector error, error msg:%s", err)
	}
	if si == nil || si.Config == nil {
		logger.Error("can't find connector")
		return fmt.Errorf("can't find connector")
	}

	config := new(ldap.Config)
	err = commonmodels.IToi(si.Config, config)
	if err != nil {
		return err
	}
	l, err := ldapv3.Dial("tcp", config.Host)
	if err != nil {
		logger.Errorf("ldap dial host:%s error, error msg:%s", config.Host, err)
		return err
	}
	defer l.Close()

	err = l.Bind(config.BindDN, config.BindPW)
	if err != nil {
		logger.Errorf("ldap bind host:%s error, error msg:%s", config.Host, err)
		return err
	}

	searchRequest := ldapv3.NewSearchRequest(
		config.GroupSearch.BaseDN,
		ldapv3.ScopeWholeSubtree, ldapv3.NeverDerefAliases, 0, 0, false,
		config.GroupSearch.Filter, // The filter to apply
		[]string{config.GroupSearch.NameAttr, config.UserSearch.NameAttr, config.UserSearch.PreferredUsernameAttrAttr,
			config.UserSearch.EmailAttr}, // A list attributes to retrieve
		nil,
	)

	sr, err := l.Search(searchRequest)
	if err != nil {
		logger.Errorf("ldap search host:%s error, error msg:%s", config.Host, err)
		return err
	}
	for _, entry := range sr.Entries {
		account := config.UserSearch.PreferredUsernameAttrAttr
		name := account
		if len(config.UserSearch.NameAttr) != 0 {
			name = config.UserSearch.NameAttr
		}
		_, err := SyncUser(&SyncUserInfo{
			Account:      entry.GetAttributeValue(account),
			Name:         entry.GetAttributeValue(name),
			Email:        entry.GetAttributeValue(config.UserSearch.EmailAttr),
			IdentityType: si.ID, // ldap may have not only one instance, so use id as identityType
		}, false, logger)
		if err != nil {
			logger.Errorf("ldap host:%s sync user error, error msg:%s", config.Host, err)
			return err
		}
	}
	return nil
}

func GetUser(uid string, logger *zap.SugaredLogger) (*types.UserInfo, error) {
	user, err := orm.GetUserByUid(uid, repository.DB)
	if err != nil {
		logger.Errorf("GetUser getUserByUid:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}
	if user == nil {
		return nil, nil
	}
	userLogin, err := orm.GetUserLogin(uid, user.Account, config.AccountLoginType, repository.DB)
	if err != nil {
		logger.Errorf("GetUser GetUserLogin:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}
	userInfo := mergeUserLogin([]models.User{*user}, []models.UserLogin{*userLogin}, logger)
	userInfoRes := userInfo[0]
	userInfoRes.HasAPIToken = len(userInfoRes.APIToken) != 0
	userInfoRes.APIToken = ""
	userInfoRes.APITokenEnabled = user.APITokenEnabled

	userGroups, err := orm.ListUserGroupByUID(uid, repository.DB)
	if err != nil {
		logger.Errorf("GetUser GetUserGroup:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}

	allUserGroup, err := orm.GetAllUserGroup(repository.DB)
	if err != nil {
		logger.Errorf("GetUser GetAllUserGroup:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}
	userGroups = append(userGroups, allUserGroup)

	userGroupList := make([]*types.UserGroup, 0)
	for _, userGroup := range userGroups {
		userGroupItem := &types.UserGroup{
			Name: userGroup.GroupName,
		}
		roleList, err := orm.ListSystemRoleByGroupID(userGroup.GroupID, repository.DB)
		if err != nil {
			logger.Errorf("GetUser GetRoleList:%s error, error msg:%s", userGroup.GroupID, err.Error())
			return nil, err
		}

		for _, role := range roleList {
			userGroupItem.SystemRoleNames = append(userGroupItem.SystemRoleNames, role.Name)
		}

		userGroupList = append(userGroupList, userGroupItem)
	}
	userInfoRes.UserGroups = userGroupList

	isSystemAdmin, err := checkUserIsSystemAdmin(uid, repository.DB)
	if err != nil {
		logger.Errorf("GetUser checkUserIsSystemAdmin uid:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}
	if isSystemAdmin {
		userInfoRes.Admin = true
		userInfoRes.APITokenEnabled = true
	}

	userMFA, err := orm.GetUserMFA(uid, repository.DB)
	if err != nil {
		logger.Errorf("GetUser GetUserMFA:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}
	userInfoRes.MFAEnabled = userMFA != nil && userMFA.Enabled

	mfaRequired, err := login.IsMFARequiredForUser(user.UID, logger)
	if err != nil {
		logger.Errorf("GetUser IsMFARequiredForUser:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}

	// TODO: this should be turned into explicit rotate/revoke API token operations.
	shouldRefreshAPIToken := user.APIToken == ""
	if !shouldRefreshAPIToken {
		claims, valid, err := ValidateToken(user.APIToken)
		if err != nil || !valid || claims == nil {
			shouldRefreshAPIToken = true
		} else if mfaRequired && !claims.MFAVerified {
			shouldRefreshAPIToken = true
		}
	}

	if shouldRefreshAPIToken {
		token, err := login.CreateToken(&login.Claims{
			Name:              user.Name,
			UID:               user.UID,
			Email:             user.Email,
			PreferredUsername: user.Account,
			MFAVerified:       mfaRequired,
			StandardClaims: jwt.StandardClaims{
				Audience: setting.ProductName,
				//24*365*100=876000
				ExpiresAt: time.Now().Add(876000 * time.Hour).Unix(),
			},
			FederatedClaims: login.FederatedClaims{
				ConnectorId: user.IdentityType,
				UserId:      user.Account,
			},
		})
		if err != nil {
			logger.Errorf("LocalLogin user:%s create token error, error msg:%s", user.Account, err.Error())
			return nil, err
		}
		userInfoRes.APIToken = token
		userWithToken := &models.User{
			APIToken: token,
		}
		err = orm.UpdateUser(uid, userWithToken, repository.DB)
		if err != nil {
			logger.Errorf("UpdateUser user:%s save token error:%s", user.Account, err.Error())
			return nil, err
		}
	}

	return userInfoRes, nil
}

func GenerateAPIToken(uid string, logger *zap.SugaredLogger) (string, error) {
	user, err := orm.GetUserByUid(uid, repository.DB)
	if err != nil {
		logger.Errorf("GenerateAPIToken getUserByUid:%s error, error msg:%s", uid, err.Error())
		return "", err
	}
	if user == nil {
		return "", fmt.Errorf("user not exist")
	}

	tokenEnabled, err := userCanUseAPIToken(user)
	if err != nil {
		logger.Errorf("GenerateAPIToken check user token authorization uid:%s error, error msg:%s", uid, err.Error())
		return "", err
	}
	if !tokenEnabled {
		return "", e.ErrForbidden
	}

	userMFA, err := orm.GetUserMFA(uid, repository.DB)
	if err != nil {
		logger.Errorf("GenerateAPIToken GetUserMFA:%s error, error msg:%s", uid, err.Error())
		return "", err
	}
	mfaEnabled := userMFA != nil && userMFA.Enabled

	token, err := generatePermanentAPIToken(user, mfaEnabled)
	if err != nil {
		logger.Errorf("GenerateAPIToken create token for user:%s error, error msg:%s", user.Account, err.Error())
		return "", err
	}

	err = orm.UpdateUser(uid, &models.User{
		APIToken: token,
	}, repository.DB)
	if err != nil {
		logger.Errorf("GenerateAPIToken save token for user:%s error, error msg:%s", user.Account, err.Error())
		return "", err
	}

	return token, nil
}

func ValidateAPIToken(uid, token string) (bool, error) {
	if uid == "" || token == "" {
		return false, nil
	}

	user, err := orm.GetUserByUid(uid, repository.DB)
	if err != nil {
		return false, err
	}
	if user == nil {
		return false, nil
	}

	tokenEnabled, err := userCanUseAPIToken(user)
	if err != nil {
		return false, err
	}
	if !tokenEnabled || user.APIToken == "" {
		return false, nil
	}

	return token == user.APIToken, nil
}

func userCanUseAPIToken(user *models.User) (bool, error) {
	isSystemAdmin, err := checkUserIsSystemAdmin(user.UID, repository.DB)
	if err != nil {
		return false, err
	}
	return isSystemAdmin || user.APITokenEnabled, nil
}

func generatePermanentAPIToken(user *models.User, mfaVerified bool) (string, error) {
	return login.CreateToken(&login.Claims{
		Name:              user.Name,
		UID:               user.UID,
		Email:             user.Email,
		PreferredUsername: user.Account,
		MFAVerified:       mfaVerified,
		StandardClaims: jwt.StandardClaims{
			Audience: setting.ProductName,
			// 24*365*100=876000
			ExpiresAt: time.Now().Add(876000 * time.Hour).Unix(),
			Id:        uuid.NewString(),
		},
		FederatedClaims: login.FederatedClaims{
			ConnectorId: user.IdentityType,
			UserId:      user.Account,
		},
	})
}

func GetUserSetting(uid string, logger *zap.SugaredLogger) (*types.UserSetting, error) {
	user, err := orm.GetUserByUid(uid, repository.DB)
	if err != nil {
		logger.Errorf("GetUser getUserByUid:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}
	if user == nil {
		return nil, nil
	}
	userSetting, err := mongodb.NewUserSettingColl().GetUserSettingByUid(uid)
	if err != nil {
		logger.Errorf("GetUser GetUserSettingByUid:%s error, error msg:%s", uid, err.Error())
		return nil, err
	}
	ret := &types.UserSetting{
		Uid: uid,
	}
	if userSetting != nil {
		ret.Theme = userSetting.Theme
		ret.LogBgColor = userSetting.LogBgColor
		ret.LogFontColor = userSetting.LogFontColor
	}
	return ret, nil
}

func SearchUserByAccount(args *QueryArgs, logger *zap.SugaredLogger) (*types.UsersResp, error) {
	if args.IdentityType == allIdentityTypes {
		users, err := orm.ListUsersByAccount(args.Account, repository.DB)
		if err != nil {
			logger.Errorf("SearchUserByAccount ListUsersByAccount account:%s error, error msg:%s", args.Account, err.Error())
			return nil, err
		}
		return buildUsersRespFromModels(users, logger)
	}

	user, err := orm.GetUserByAccountAndMFAEnabled(args.Account, args.IdentityType, args.MFAEnabled, repository.DB)
	if err != nil {
		logger.Errorf("SearchUserByAccount GetUser By account:%s error, error msg:%s", args.Account, err.Error())
		return nil, err
	}
	if user == nil {
		return &types.UsersResp{
			Users:      nil,
			TotalCount: 0,
		}, nil
	}

	return buildUsersRespFromModels([]models.User{*user}, logger)
}

func SearchUsersByEmail(args *QueryArgs, logger *zap.SugaredLogger) (*types.UsersResp, error) {
	users, err := orm.ListUsersByEmail(args.Email, repository.DB)
	if err != nil {
		logger.Errorf("SearchUsersByEmail ListUsersByEmail email:%s error, error msg:%s", args.Email, err.Error())
		return nil, err
	}
	return buildUsersRespFromContactModels(users), nil
}

func SearchUsersByPhone(args *QueryArgs, logger *zap.SugaredLogger) (*types.UsersResp, error) {
	users, err := orm.ListUsersByPhone(args.Phone, repository.DB)
	if err != nil {
		logger.Errorf("SearchUsersByPhone ListUsersByPhone phone:%s error, error msg:%s", args.Phone, err.Error())
		return nil, err
	}
	return buildUsersRespFromContactModels(users), nil
}

func buildUsersRespFromContactModels(users []models.User) *types.UsersResp {
	usersInfo := make([]*types.UserInfo, 0, len(users))
	for _, user := range users {
		usersInfo = append(usersInfo, &types.UserInfo{
			Uid:          user.UID,
			Name:         user.Name,
			Email:        user.Email,
			Phone:        user.Phone,
			IdentityType: user.IdentityType,
			Account:      user.Account,
		})
	}

	return &types.UsersResp{
		Users:      usersInfo,
		TotalCount: int64(len(usersInfo)),
	}
}

func buildUsersRespFromModels(users []models.User, logger *zap.SugaredLogger) (*types.UsersResp, error) {
	if len(users) == 0 {
		return &types.UsersResp{
			Users:      nil,
			TotalCount: 0,
		}, nil
	}

	uids := make([]string, 0, len(users))
	for _, user := range users {
		uids = append(uids, user.UID)
	}

	userLogins, err := orm.ListUserLogins(uids, repository.DB)
	if err != nil {
		logger.Errorf("buildUsersRespFromModels ListUserLogins By uids:%s error, error msg:%s", uids, err.Error())
		return nil, err
	}

	usersInfo := mergeUserLogin(users, *userLogins, logger)
	if err := fillUsersSystemRoleBindings(usersInfo, logger); err != nil {
		logger.Errorf("buildUsersRespFromModels fillUsersSystemRoleBindings error, error msg:%s", err.Error())
		return nil, err
	}

	return &types.UsersResp{
		Users:      usersInfo,
		TotalCount: int64(len(usersInfo)),
	}, nil
}

func SearchUsers(args *QueryArgs, logger *zap.SugaredLogger) (*types.UsersResp, error) {
	// normalize args.Order to avoid SQL injection since it is concatenated into the ORDER BY clause.
	switch strings.ToUpper(string(args.Order)) {
	case string(setting.ListUserOrderAsc):
		args.Order = setting.ListUserOrderAsc
	default:
		args.Order = setting.ListUserOrderDesc
	}

	namespace := args.Project
	if namespace == "" {
		namespace = "*"
	}

	var count int64
	var err error
	if len(args.Roles) == 0 {
		count, err = orm.GetUsersCount(args.Name, args.MFAEnabled)
		if err != nil {
			logger.Errorf("SeachUsers GetUsersCount By name:%s error, error msg:%s", args.Name, err.Error())
			return nil, err
		}
	} else {
		count, err = orm.GetUsersCountByRoles(args.Name, args.Roles, namespace, args.MFAEnabled)
		if err != nil {
			logger.Errorf("SeachUsers GetUsersCount By name:%s error, error msg:%s", args.Name, err.Error())
			return nil, err
		}
	}

	if count == 0 {
		return &types.UsersResp{
			TotalCount: 0,
		}, nil
	}

	var us []models.User
	var users []models.UserWithLoginTime
	if len(args.Roles) == 0 {
		if args.OrderBy == setting.ListUserOrderByLoginTime {
			users, err = orm.ListUsersByLoginTime(args.Page, args.PerPage, args.Name, args.Order, args.MFAEnabled, repository.DB)
		} else {
			us, err = orm.ListUsers(args.Page, args.PerPage, args.Name, args.MFAEnabled, repository.DB)
			users = models.UsersToUserWithLoginTimes(us)
		}
		if err != nil {
			logger.Errorf("SeachUsers SeachUsers By name:%s error, error msg:%s", args.Name, err.Error())
			return nil, err
		}
	} else {
		if args.OrderBy == setting.ListUserOrderByLoginTime {
			users, err = orm.ListUsersByNameAndRoleWithLoginTime(args.Page, args.PerPage, args.Name, args.Roles, namespace, args.Order, args.MFAEnabled, repository.DB)
			if err != nil {
				logger.Errorf("SeachUsers SeachUsers By name:%s error, error msg:%s", args.Name, err.Error())
				return nil, err
			}
		} else {
			us, err = orm.ListUsersByNameAndRole(args.Page, args.PerPage, args.Name, args.Roles, namespace, args.MFAEnabled, repository.DB)
			if err != nil {
				logger.Errorf("SeachUsers SeachUsers By name:%s error, error msg:%s", args.Name, err.Error())
				return nil, err
			}
			users = models.UsersToUserWithLoginTimes(us)
		}
	}

	var uids []string
	for _, user := range users {
		uids = append(uids, user.UID)
	}

	var usersInfo []*types.UserInfo
	if args.OrderBy == setting.ListUserOrderByLoginTime {
		for _, user := range users {
			usersInfo = append(usersInfo, &types.UserInfo{
				LastLoginTime:   user.LastLoginTime,
				Uid:             user.UID,
				Phone:           user.Phone,
				Name:            user.Name,
				Email:           user.Email,
				IdentityType:    user.IdentityType,
				Account:         user.Account,
				MFAEnabled:      user.MFAEnabled,
				APITokenEnabled: user.APITokenEnabled,
			})
		}
	} else {
		userLogins, err := orm.ListUserLogins(uids, repository.DB)
		if err != nil {
			logger.Errorf("SeachUsers ListUserLogins By uids:%s error, error msg:%s", uids, err.Error())
			return nil, err
		}
		usersInfo = mergeUserLoginWithLoginTime(users, *userLogins, logger)
	}

	if err := fillUsersSystemRoleBindings(usersInfo, logger); err != nil {
		logger.Errorf("SearchUsers fillUsersSystemRoleBindings error, error msg:%s", err.Error())
		return nil, err
	}

	return &types.UsersResp{
		Users:      usersInfo,
		TotalCount: count,
	}, nil
}

func fillUsersSystemRoleBindings(usersInfo []*types.UserInfo, logger *zap.SugaredLogger) error {
	if len(usersInfo) == 0 {
		return nil
	}

	uids := make([]string, 0, len(usersInfo))
	seen := make(map[string]struct{}, len(usersInfo))
	for _, userInfo := range usersInfo {
		if userInfo == nil || userInfo.Uid == "" {
			continue
		}
		if _, ok := seen[userInfo.Uid]; ok {
			continue
		}
		seen[userInfo.Uid] = struct{}{}
		uids = append(uids, userInfo.Uid)
	}
	if len(uids) == 0 {
		return nil
	}

	rolesByUID, err := ListRolesByNamespaceAndUserIDs("*", uids, logger)
	if err != nil {
		return err
	}

	for _, userInfo := range usersInfo {
		if userInfo == nil {
			continue
		}

		roles := rolesByUID[userInfo.Uid]
		roleBindings := make([]*types.RoleBinding, 0, len(roles))
		for _, role := range roles {
			roleBindings = append(roleBindings, &types.RoleBinding{
				UID:  userInfo.Uid,
				Role: role.Name,
			})
			if role.Name == string(setting.SystemAdmin) {
				userInfo.Admin = true
				userInfo.APITokenEnabled = true
			}
		}
		userInfo.SystemRoleBindings = roleBindings
	}

	return nil
}

func mergeUserLoginWithLoginTime(users []models.UserWithLoginTime, userLogins []models.UserLogin, logger *zap.SugaredLogger) []*types.UserInfo {
	userLoginMap := make(map[string]models.UserLogin)
	for _, userLogin := range userLogins {
		userLoginMap[userLogin.UID] = userLogin
	}
	var usersInfo []*types.UserInfo
	for _, user := range users {
		if userLogin, ok := userLoginMap[user.UID]; ok {
			usersInfo = append(usersInfo, &types.UserInfo{
				LastLoginTime:   userLogin.LastLoginTime,
				Uid:             user.UID,
				Phone:           user.Phone,
				Name:            user.Name,
				Email:           user.Email,
				IdentityType:    user.IdentityType,
				Account:         user.Account,
				MFAEnabled:      user.MFAEnabled,
				APITokenEnabled: user.APITokenEnabled,
			})
		} else {
			logger.Error("user:%s login info not exist")
		}
	}
	return usersInfo
}

func mergeUserLogin(users []models.User, userLogins []models.UserLogin, logger *zap.SugaredLogger) []*types.UserInfo {
	userLoginMap := make(map[string]models.UserLogin)
	for _, userLogin := range userLogins {
		userLoginMap[userLogin.UID] = userLogin
	}
	var usersInfo []*types.UserInfo
	for _, user := range users {
		if userLogin, ok := userLoginMap[user.UID]; ok {
			usersInfo = append(usersInfo, &types.UserInfo{
				LastLoginTime:   userLogin.LastLoginTime,
				Uid:             user.UID,
				Phone:           user.Phone,
				Name:            user.Name,
				Email:           user.Email,
				IdentityType:    user.IdentityType,
				Account:         user.Account,
				MFAEnabled:      user.MFAEnabled,
				APIToken:        user.APIToken,
				APITokenEnabled: user.APITokenEnabled,
			})
		} else {
			logger.Error("user:%s login info not exist")
		}
	}
	return usersInfo
}

func SearchUsersByUIDs(uids []string, mfaEnabled *bool, logger *zap.SugaredLogger) (*types.UsersResp, error) {
	users, err := orm.ListUsersByUIDs(uids, mfaEnabled, repository.DB)
	if err != nil {
		logger.Errorf("SearchUsersByUIDs SeachUsers By uids:%s error, error msg:%s", uids, err.Error())
		return nil, err
	}
	return buildUsersRespFromModels(users, logger)
}

func getLoginId(user *models.User, loginType config.LoginType) string {
	switch loginType {
	case config.AccountLoginType:
		return user.Account
	default:
		return user.Account
	}

}

func DeleteUserByUID(uid string, logger *zap.SugaredLogger) error {
	tx := repository.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()
	err := orm.DeleteUserByUid(uid, tx)
	if err != nil {
		tx.Rollback()
		logger.Errorf("DeleteUserByUID DeleteUserByUid :%s error, error msg:%s", uid, err.Error())
		return err
	}
	err = orm.DeleteUserLoginByUid(uid, tx)
	if err != nil {
		tx.Rollback()
		logger.Errorf("DeleteUserByUID DeleteUserLoginByUid:%s error, error msg:%s", uid, err.Error())
		return err
	}
	err = orm.DeleteUserMFA(uid, tx)
	if err != nil {
		tx.Rollback()
		logger.Errorf("DeleteUserByUID DeleteUserMFA:%s error, error msg:%s", uid, err.Error())
		return err
	}
	err = mongodb.NewUserSettingColl().DeleteUserSettingByUid(uid)
	if err != nil {
		tx.Rollback()
		logger.Errorf("DeleteUserByUID DeleteUserSettingByUid:%s error, error msg:%s", uid, err.Error())
		return err
	}
	err = DeleteCollaborationModeByUid(uid)
	if err != nil {
		tx.Rollback()
		logger.Errorf("DeleteUserByUID DeleteCollaborationModeByUid:%s error, error msg:%s", uid, err.Error())
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}

	if err := login.NewOAuthService().RevokeUserSessions(uid); err != nil {
		logger.Warnf("failed to revoke OAuth sessions for deleted user %s: %v", uid, err)
	}

	if err := login.SyncUserMFAEnabledCache(uid, false); err != nil {
		logger.Warnf("failed to sync mfa cache for deleted user %s: %v", uid, err)
	}

	if err := zadigCache.NewRedisCache(config.RedisUserTokenDB()).Delete(uid); err != nil {
		logger.Warnf("failed to invalidate token for deleted user %s: %v", uid, err)
	}

	return nil
}

func DeleteCollaborationModeByUid(uid string) error {
	// cleanup collaboration resources
	err := aslanmongodb.NewCollaborationInstanceColl().LogicDeleteByUserID(uid)
	if err != nil {
		return fmt.Errorf("failed to delete collaboration instance for user: %s, error: %w", uid, err)
	}

	err = aslanmongodb.NewCollaborationModeColl().DeleteUser(uid)
	if err != nil {
		return fmt.Errorf("failed to delete collaboration mode for user: %s, error: %w", uid, err)
	}

	return nil
}

//go:embed retrieve.html
var retrieveHemlTemplate []byte

func Retrieve(account string, logger *zap.SugaredLogger) error {
	// Check shared configuration before looking up the account so every account gets the same error.
	systemConfigClient := systemconfig.New()
	email, err := systemConfigClient.GetEmailHost()
	if err != nil {
		logger.Errorf("Retrieve GetEmailHost error, error msg:%s", err)
		return fmt.Errorf("找回密码服务暂不可用，请联系管理员")
	}
	emailSvc, err := systemConfigClient.GetEmailService()
	if err != nil {
		logger.Errorf("Retrieve GetEmailService error, error msg:%s", err)
		return fmt.Errorf("找回密码服务暂不可用，请联系管理员")
	}
	user, err := orm.GetUser(account, config.SystemIdentityType, repository.DB)
	if err != nil {
		logger.Errorf("Retrieve GetUser:%s error, error msg:%s ", account, err)
		return fmt.Errorf("找回密码服务暂不可用，请联系管理员")
	}
	if user == nil {
		logger.Errorf("Retrieve account:%s user not exist", account)
		return nil
	}
	if len(user.Email) == 0 {
		logger.Errorf("the account:%s has not email", account)
		return nil
	}

	token, err := login.CreateToken(&login.Claims{
		Name:  user.Name,
		UID:   user.UID,
		Email: user.Email,
		StandardClaims: jwt.StandardClaims{
			Audience:  setting.ProductName,
			ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
		},
		FederatedClaims: login.FederatedClaims{
			UserId:      user.Account,
			ConnectorId: user.IdentityType,
		},
	})
	if err != nil {
		logger.Errorf("Retrieve user:%s create token error, error msg:%s", user.Account, err)
		return nil
	}
	v := url.Values{}
	v.Add("idtoken", token)
	retrieveURL := configbase.SystemAddress() + "/signin?" + v.Encode()
	body, err := mail.RenderEmailTemplate(retrieveURL, string(retrieveHemlTemplate))
	if err != nil {
		logger.Errorf("Retrieve renderEmailTemplate error, error msg:%s ", err)
		return nil
	}

	err = mail.SendEmail(&mail.EmailParams{
		From:          emailSvc.Address,
		To:            user.Email,
		Subject:       "重置密码",
		Host:          email.Name,
		UserName:      email.UserName,
		Password:      email.Password,
		TlsSkipVerify: email.TlsSkipVerify,
		Port:          email.Port,
		Body:          body,
	})
	if err != nil {
		logger.Errorf("Retrieve SendEmail error, error msg:%s ", err)
	}
	return nil
}

func CreateUser(args *User, logger *zap.SugaredLogger) (*models.User, error) {
	uid, _ := uuid.NewUUID()
	user := &models.User{
		Name:         args.Name,
		Email:        args.Email,
		IdentityType: config.SystemIdentityType,
		Phone:        args.Phone,
		Account:      args.Account,
		UID:          uid.String(),
	}

	matched, err := isValidStrongPassword(args.Password)
	if err != nil {
		return nil, e.ErrCreateUser.AddErr(err)
	}
	if !matched {
		return nil, e.ErrCreateUser.AddDesc("密码必须包含大小写字母和数字，且长度不小于8位")
	}

	tx := repository.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()
	err = orm.CreateUser(user, tx)
	if err != nil {
		tx.Rollback()
		logger.Errorf("CreateUser CreateUser :%v error, error msg:%s", user, err.Error())
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
			return nil, e.ErrCreateUser.AddErr(err).AddDesc("存在相同用户名")
		}
		return nil, e.ErrCreateUser.AddErr(err)
	}
	hashedPassword, _ := bcrypt.GenerateFromPassword([]byte(args.Password), bcrypt.DefaultCost)
	userLogin := &models.UserLogin{
		UID:           user.UID,
		Password:      string(hashedPassword),
		LastLoginTime: 0,
		LoginId:       getLoginId(user, config.AccountLoginType),
		LoginType:     int(config.AccountLoginType),
	}
	err = orm.CreateUserLogin(userLogin, tx)
	if err != nil {
		tx.Rollback()
		logger.Errorf("CreateUser CreateUserLogin:%v error, error msg:%s", user, err.Error())
		return nil, err
	}
	return user, tx.Commit().Error
}

func UpdateUser(uid string, args *UpdateUserInfo, _ *zap.SugaredLogger) error {
	updates := make(map[string]interface{})
	if args.Name != "" {
		updates["name"] = args.Name
	}
	if args.Email != "" {
		updates["email"] = args.Email
	}
	if args.Phone != "" {
		updates["phone"] = args.Phone
	}
	if args.APITokenEnabled != nil {
		updates["api_token_enabled"] = *args.APITokenEnabled
		if !*args.APITokenEnabled {
			updates["api_token"] = ""
		}
	}
	return orm.UpdateUserValues(uid, updates, repository.DB)
}

func UpdateUserSetting(uid string, args *UserSetting) error {
	userSetting := &models.UserSetting{
		UID:          uid,
		Theme:        args.Theme,
		LogBgColor:   args.LogBgColor,
		LogFontColor: args.LogFontColor,
	}
	err := mongodb.NewUserSettingColl().UpsertUserSetting(userSetting)
	if err != nil {
		return e.ErrUpdateUser.AddErr(err)
	}
	return nil
}

func UpdatePassword(args *Password, logger *zap.SugaredLogger) error {
	matched, err := isValidStrongPassword(args.NewPassword)
	if err != nil {
		return e.ErrCreateUser.AddErr(err)
	}
	if !matched {
		return e.ErrCreateUser.AddDesc("密码必须包含大小写字母和数字，且长度不小于8位")
	}

	user, err := orm.GetUserByUid(args.Uid, repository.DB)
	if err != nil {
		logger.Errorf("UpdatePassword GetUserByUid:%s error, error msg:%s", args.Uid, err.Error())
		return err
	}
	if user == nil {
		return fmt.Errorf("user not exist")
	}
	userLogin, err := orm.GetUserLogin(user.UID, user.Account, config.AccountLoginType, repository.DB)
	if err != nil {
		logger.Errorf("UpdatePassword GetUserLogin:%s error, error msg:%s", args.Uid, err.Error())
		return err
	}
	if userLogin == nil {
		logger.Errorf("UpdatePassword GetUserLogin:%s not exist", args.Uid)
		return fmt.Errorf("userLogin not exist")
	}
	password := []byte(args.OldPassword)
	err = bcrypt.CompareHashAndPassword([]byte(userLogin.Password), password)
	if err == bcrypt.ErrMismatchedHashAndPassword {
		return fmt.Errorf("password is wrong")
	}
	if err != nil {
		logger.Errorf("UpdatePassword CompareHashAndPassword userLogin password:%s, password:%s error,"+
			" error msg:%s", userLogin.Password, password, err.Error())
		return err
	}
	hashedPassword, _ := bcrypt.GenerateFromPassword([]byte(args.NewPassword), bcrypt.DefaultCost)
	userLogin = &models.UserLogin{
		UID:      user.UID,
		Password: string(hashedPassword),
	}
	err = orm.UpdateUserLogin(user.UID, userLogin, repository.DB)
	if err != nil {
		logger.Errorf("UpdatePassword UpdateUserLogin:%v error, error msg:%s", userLogin, err.Error())
		return err
	}
	if err := login.NewOAuthService().RevokeUserSessions(user.UID); err != nil {
		logger.Warnf("failed to revoke OAuth sessions after password update, uid: %s, err: %v", user.UID, err)
	}
	return nil
}

func Reset(args *ResetParams, logger *zap.SugaredLogger) error {
	matched, err := isValidStrongPassword(args.Password)
	if err != nil {
		return e.ErrCreateUser.AddErr(err)
	}
	if !matched {
		return e.ErrCreateUser.AddDesc("密码必须包含大小写字母和数字，且长度不小于8位")
	}

	user, err := orm.GetUserByUid(args.Uid, repository.DB)
	if err != nil {
		logger.Errorf("Reset GetUserByUid:%s error, error msg:%s", args.Uid, err)
		return err
	}
	if user == nil {
		logger.Error("user not exist")
		return fmt.Errorf("user not exist")
	}

	hashedPassword, _ := bcrypt.GenerateFromPassword([]byte(args.Password), bcrypt.DefaultCost)
	userLogin := &models.UserLogin{
		UID:      user.UID,
		Password: string(hashedPassword),
	}
	err = orm.UpdateUserLogin(user.UID, userLogin, repository.DB)
	if err != nil {
		logger.Errorf("UpdatePassword UpdateUserLogin:%v error, error msg:%s", userLogin, err.Error())
		return err
	}
	if err := login.NewOAuthService().RevokeUserSessions(user.UID); err != nil {
		logger.Warnf("failed to revoke OAuth sessions after password reset, uid: %s, err: %v", user.UID, err)
	}
	return nil
}

func bindNewLarkUser(user *models.User, tx *gorm.DB) error {
	groupID, roleName := config.LarkDefaults(user.IdentityType)
	if groupID != "" {
		group, err := orm.GetUserGroup(groupID, tx)
		if err != nil {
			return fmt.Errorf("get default Lark group: %w", err)
		}
		if group.GroupID == "" {
			return fmt.Errorf("default Lark group %q does not exist", groupID)
		}
		if err := orm.CreateGroupBinding(group.GroupID, user.UID, tx); err != nil {
			return fmt.Errorf("bind default Lark group: %w", err)
		}
	}
	if roleName == "" {
		return nil
	}
	role, err := orm.GetRole(roleName, "*", tx)
	if err != nil {
		return fmt.Errorf("get default Lark system role: %w", err)
	}
	if role.ID == 0 {
		return fmt.Errorf("default Lark system role %q does not exist", roleName)
	}
	return orm.CreateRoleBinding(&models.NewRoleBinding{UID: user.UID, RoleID: role.ID}, tx)
}

func SyncUser(syncUserInfo *SyncUserInfo, ifUpdateLoginTime bool, logger *zap.SugaredLogger) (*models.User, error) {
	user, err := orm.GetUser(syncUserInfo.Account, syncUserInfo.IdentityType, repository.DB)
	if err != nil {
		logger.Errorf("SyncUser get user:%s error, error msg:%s", syncUserInfo.Account, err.Error())
		return nil, err
	}
	tx := repository.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()
	if user == nil {
		uid, _ := uuid.NewUUID()
		user = &models.User{
			UID:          uid.String(),
			Name:         syncUserInfo.Name,
			Account:      syncUserInfo.Account,
			Email:        syncUserInfo.Email,
			Phone:        syncUserInfo.Phone,
			IdentityType: syncUserInfo.IdentityType,
		}
		err = orm.CreateUser(user, tx)
		if err != nil {
			tx.Rollback()
			logger.Errorf("SyncUser create user:%s error, error msg:%s", syncUserInfo.Account, err.Error())
			return nil, err
		}
		if err := bindNewLarkUser(user, tx); err != nil {
			tx.Rollback()
			return nil, fmt.Errorf("bind new Lark user: %w", err)
		}
	} else {
		err = orm.UpdateUser(user.UID, &models.User{
			Name:    syncUserInfo.Name,
			Account: syncUserInfo.Account,
			Email:   syncUserInfo.Email,
			Phone:   syncUserInfo.Phone,
		}, tx)
		if err != nil {
			tx.Rollback()
			logger.Errorf("SyncUser update user:%s error, error msg:%s", syncUserInfo.Account, err.Error())
			return nil, err
		}
	}
	userLogin, err := orm.GetUserLogin(user.UID, user.Account, config.AccountLoginType, tx)
	if err != nil {
		tx.Rollback()
		logger.Errorf("UpdateLoginInfo get user:%s login error, error msg:%s", user.UID, err.Error())
		return nil, err
	}
	var lastLoginTime int64 = 0
	if userLogin != nil {
		lastLoginTime = userLogin.LastLoginTime
	}
	err = login.CheckSignature(lastLoginTime, logger)
	if err != nil {
		tx.Rollback()
		logger.Errorf("UpdateLoginInfo check signature fail, user:%s, error msg:%s", user.UID, err.Error())
		return nil, err
	}
	if userLogin != nil {
		if ifUpdateLoginTime {
			userLogin.LastLoginTime = time.Now().Unix()
			err = orm.UpdateUserLogin(user.UID, userLogin, tx)
			if err != nil {
				tx.Rollback()
				logger.Errorf("UpdateLoginInfo update user:%s login error, error msg:%s", user.UID, err.Error())
				return nil, err
			}
		}
	} else {
		userLoginModel := &models.UserLogin{
			UID:       user.UID,
			LoginId:   getLoginId(user, config.AccountLoginType),
			LoginType: int(config.AccountLoginType),
		}
		if ifUpdateLoginTime {
			userLoginModel.LastLoginTime = time.Now().Unix()
		}

		err = orm.CreateUserLogin(userLoginModel, tx)
		if err != nil {
			tx.Rollback()
			logger.Errorf("UpdateLoginInfo create user:%s login error, error msg:%s", user.UID, err.Error())
			return nil, err
		}
	}
	err = tx.Commit().Error
	if err != nil {
		logger.Errorf("SyncUser tx commit error, error msg:%s ", err)
		return nil, err
	}
	return user, nil
}

func GetUserCount(logger *zap.SugaredLogger) (*types.UserStatistics, error) {
	userCountByType, err := orm.CountUserByType(repository.DB)
	if err != nil {
		logger.Errorf("Failed to count user by type from db, the error is: %s", err.Error())
		return nil, err
	}

	vendorClient := plutusenterprise.New()
	err = vendorClient.Health()
	if err != nil {
		return nil, err
	}

	status, checkErr := vendorClient.CheckZadigXLicenseStatus()
	if checkErr != nil {
		return nil, checkErr
	}

	totalActiveUser, err := orm.CountActiveUser(status.UpdatedAt, repository.DB)
	if err != nil {
		logger.Errorf("Failed to count user by type from db, the error is: %s", err.Error())
		return nil, err
	}

	totalUser, err := orm.CountUser(repository.DB)
	if err != nil {
		logger.Errorf("Failed to count total user from db, the error is: %s", err.Error())
		return nil, err
	}
	return &types.UserStatistics{
		UserByType: userCountByType,
		ActiveUser: totalActiveUser,
		TotalUser:  totalUser,
	}, nil
}

func CheckDuplicateUser(username string, logger *zap.SugaredLogger) error {
	user, err := orm.GetUser(username, "system", repository.DB)
	if err != nil {
		return err
	}
	if user == nil {
		return nil
	}
	return fmt.Errorf("user is duplicated")
}

const (
	UppercaseValidator = `[A-Z]+`
	LowercaseValidator = `[a-z]+`
	DigitValidator     = `\d+`
	LengthValidator    = `.{8,}`
)

func isValidStrongPassword(password string) (bool, error) {
	hasUppercase, err := regexp.MatchString(UppercaseValidator, password)
	if err != nil {
		return false, err
	}
	hasLowercase, err := regexp.MatchString(LowercaseValidator, password)
	if err != nil {
		return false, err
	}
	hasDigit, err := regexp.MatchString(DigitValidator, password)
	if err != nil {
		return false, err
	}
	hasValidLength, err := regexp.MatchString(LengthValidator, password)
	if err != nil {
		return false, err
	}

	return hasUppercase && hasLowercase && hasDigit && hasValidLength, nil
}
