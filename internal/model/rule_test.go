package model

import (
	"strings"
	"testing"
)

func TestValidName(t *testing.T) {
	for _, name := range []string{"admin", "ops.backup-1_2", strings.Repeat("a", 63)} {
		if !ValidName(name) {
			t.Errorf("%q 应是合法的名称", name)
		}
	}
	for _, name := range []string{"", "a b", "张三", "a/b", strings.Repeat("a", 64)} {
		if ValidName(name) {
			t.Errorf("%q 应是不合法的名称", name)
		}
	}
}

func TestCheckAdminUser(t *testing.T) {
	// 字符不限：中文、符号均可；仅不允许空白字符。
	for _, name := range []string{"admin", "张三", "ops@公司", "a/b#c", "1", strings.Repeat("张", 21)} {
		if err := CheckAdminUser(name); err != nil {
			t.Errorf("%q 应是合法的用户名: %v", name, err)
		}
	}
	for name, want := range map[string]string{
		"":                      "不可为空",
		"张 三":                   "空白",
		" admin":                "空白",
		"admin ":                "空白",
		"admin\t":               "空白",
		strings.Repeat("张", 22): "最多 63 字节",
	} {
		err := CheckAdminUser(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckAdminUser(%q) = %v, 应包含「%s」", name, err, want)
		}
		if ValidAdminUser(name) {
			t.Errorf("%q 应是不合法的用户名", name)
		}
	}
}

func TestCheckPassword(t *testing.T) {
	// 长度和字符均不限：一位密码、中文、超过 72 字节均可。
	for _, pw := range []string{"1", "123", "张三", "p@ss{w}ord", strings.Repeat("a", 200), strings.Repeat("密", 60)} {
		if err := CheckPassword(pw); err != nil {
			t.Errorf("密码 %q 应合法: %v", pw, err)
		}
	}
	for pw, want := range map[string]string{
		"":           "不可为空",
		"pass word":  "第 5 个字符",
		"password ":  "空白",
		"password\n": "空白",
	} {
		err := CheckPassword(pw)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckPassword(%q) = %v, 应包含「%s」", pw, err, want)
		}
	}
}
