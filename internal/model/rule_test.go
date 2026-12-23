package model

import (
	"strings"
	"testing"
)

func TestValidUserName(t *testing.T) {
	for _, name := range []string{"admin", "ops.backup-1_2", strings.Repeat("a", 63)} {
		if !ValidUserName(name) {
			t.Errorf("%q 应是合法的用户名", name)
		}
	}
	for _, name := range []string{"", "a b", "张三", "a/b", strings.Repeat("a", 64)} {
		if ValidUserName(name) {
			t.Errorf("%q 应是不合法的用户名", name)
		}
	}
}

func TestCheckPassword(t *testing.T) {
	for _, pw := range []string{"12345678", strings.Repeat("a", 72)} {
		if err := CheckPassword(pw); err != nil {
			t.Errorf("长度 %d 的密码应合法: %v", len(pw), err)
		}
	}
	for _, pw := range []string{"1234567", strings.Repeat("a", 73), strings.Repeat("密", 25)} {
		if err := CheckPassword(pw); err == nil {
			t.Errorf("长度 %d 的密码应不合法", len(pw))
		}
	}
}
