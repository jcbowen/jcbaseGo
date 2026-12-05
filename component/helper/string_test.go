package helper

import (
	"testing"

	"gorm.io/gorm/schema"
)

// TestConvertCamelToSnakeMatchGorm 验证 ConvertCamelToSnake 与 GORM 命名策略完全一致
// 背景：ModelParse 依赖该函数从字段名推导列名，必须与 AutoMigrate 实际建列名一致，
// 否则 crud 更新字段白名单会漏掉列（历史上 ProjectID 被错转为 project_i_d 导致更新失效）
func TestConvertCamelToSnakeMatchGorm(t *testing.T) {
	ns := schema.NamingStrategy{}
	names := []string{
		// 本项目模型中出现过/易踩坑的连续大写字段
		"ProjectID", "ParentID", "ModuleID", "TaskID", "UserID", "RoleID", "PermissionID",
		"DepartmentID", "ManagerIDs", "MemberIDs", "DefaultDispatcherIDs", "DefaultAcceptorIDs",
		"DefaultMemberIDs", "ReceiverID", "RelatedID", "AcceptorID", "OperatorID", "ProposerID",
		"HandlerID", "TicketID", "AppID", "ClientID", "ExternalID", "CreatorID", "DepartmentIDs",
		// 常规驼峰
		"HelloWorld", "UserName", "CreatedAt", "UpdatedAt", "DeletedAt", "Name", "Status", "Sort",
		// 缩写开头 / 连续大写
		"APIKey", "HTTPServer", "URLPath", "UTF8String", "GUIDField", "XMLData", "UIDMain",
		// 已带下划线
		"user_name", "project_id",
	}

	for _, name := range names {
		want := ns.ColumnName("", name)
		got := NewStr(name).ConvertCamelToSnake()
		if got != want {
			t.Errorf("ConvertCamelToSnake(%q) = %q, 期望与 GORM 一致: %q", name, got, want)
		}
	}
}

// TestConvertCamelToSnakeBasic 基础行为回归
func TestConvertCamelToSnakeBasic(t *testing.T) {
	cases := map[string]string{
		"ProjectID":          "project_id",
		"ParentID":           "parent_id",
		"ManagerIDs":         "manager_ids",
		"MemberIDs":          "member_ids",
		"DefaultMemberIDs":   "default_member_ids",
		"UserID":             "user_id",
		"AppID":              "app_id",
		"ClientID":           "client_id",
		"ExternalID":         "external_id",
		"HelloWorld":         "hello_world",
		"HTTPServer":         "http_server",
		"APIKey":             "api_key",
		"CreatedAt":          "created_at",
		"":                   "",
	}
	for input, want := range cases {
		if got := NewStr(input).ConvertCamelToSnake(); got != want {
			t.Errorf("ConvertCamelToSnake(%q) = %q, 期望 %q", input, got, want)
		}
	}
}
