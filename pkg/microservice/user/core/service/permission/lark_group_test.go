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
		name, connector, identity, group string
		lookup, missing                  bool
	}{
		{"default connector", "", "lark", "g", true, false},
		{"custom connector", "paas", "paas", "g", true, false},
		{"different connector", "paas", "lark", "g", false, false},
		{"disabled", "", "lark", "", false, false},
		{"unknown group", "", "lark", "g", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(setting.ENVLarkConnectorID, tc.connector)
			t.Setenv(setting.ENVLarkDefaultGroupID, tc.group)
			conn, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{SkipDefaultTransaction: true})
			if err != nil {
				t.Fatal(err)
			}
			if tc.lookup {
				rows := sqlmock.NewRows([]string{"group_id"})
				if !tc.missing {
					rows.AddRow("g")
				}
				mock.ExpectQuery("SELECT .* FROM .user_group.").WithArgs("g").WillReturnRows(rows)
				if !tc.missing {
					mock.ExpectExec("INSERT INTO .group_binding.").WithArgs("g", "u").WillReturnResult(sqlmock.NewResult(1, 1))
				}
			}
			err = bindNewLarkUser(&models.User{UID: "u", IdentityType: tc.identity}, db)
			if (err != nil) != tc.missing {
				t.Fatalf("unexpected binding result: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
