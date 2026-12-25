package permission

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/koderover/zadig/v2/pkg/microservice/user/core/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
)

func TestBindNewLarkUser(t *testing.T) {
	for _, tc := range []struct {
		name, connector, identity, group, role             string
		lookupGroup, lookupRole, missingGroup, missingRole bool
	}{
		{name: "default connector", identity: "lark", group: "g", lookupGroup: true},
		{name: "custom connector", connector: "paas", identity: "paas", group: "g", role: "edu-user-role", lookupGroup: true, lookupRole: true},
		{name: "different connector", connector: "paas", identity: "lark", group: "g", role: "edu-user-role"},
		{name: "disabled", identity: "lark"},
		{name: "unknown group", identity: "lark", group: "g", lookupGroup: true, missingGroup: true},
		{name: "role only", identity: "lark", role: "edu-user-role", lookupRole: true},
		{name: "unknown role after group", identity: "lark", group: "g", role: "edu-user-role", lookupGroup: true, lookupRole: true, missingRole: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(setting.ENVLarkConnectorID, tc.connector)
			t.Setenv(setting.ENVLarkDefaultGroupID, tc.group)
			t.Setenv(setting.ENVLarkDefaultRole, tc.role)
			conn, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{SkipDefaultTransaction: true})
			if err != nil {
				t.Fatal(err)
			}
			if tc.lookupGroup {
				rows := sqlmock.NewRows([]string{"group_id"})
				if !tc.missingGroup {
					rows.AddRow("g")
				}
				mock.ExpectQuery("SELECT .* FROM .user_group.").WithArgs("g").WillReturnRows(rows)
				if !tc.missingGroup {
					mock.ExpectExec("INSERT INTO .group_binding.").WithArgs("g", "u").WillReturnResult(sqlmock.NewResult(1, 1))
				}
			}
			if tc.lookupRole {
				rows := sqlmock.NewRows([]string{"id"})
				if !tc.missingRole {
					rows.AddRow(42)
				}
				mock.ExpectQuery("SELECT .* FROM .role. WHERE name = . AND namespace = .").WithArgs(tc.role, "*").WillReturnRows(rows)
				if !tc.missingRole {
					mock.ExpectExec("INSERT INTO .role_binding.").WithArgs("u", 42).WillReturnResult(sqlmock.NewResult(1, 1))
				}
			}
			err = bindNewLarkUser(&models.User{UID: "u", IdentityType: tc.identity}, db)
			if (err != nil) != (tc.missingGroup || tc.missingRole) {
				t.Fatalf("unexpected binding result: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
