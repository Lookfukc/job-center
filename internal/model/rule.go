package model

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// NameRule 是应用名、任务名的规则说明，用于错误信息。
const NameRule = "字母、数字、点、下划线、连字符，1–63 位，点不能连续出现或放在首尾"

// AccountRule 是管理员用户名和密码的规则说明，用于错误信息。
const AccountRule = "不可为空，不可包含空白字符"

// MaxAdminUserBytes 是管理员用户名的最大字节数：用户名列和执行记录的「操作人」列宽度相同。
const MaxAdminUserBytes = 63

// ValidName 判断应用名、任务名是否合法：字母、数字、点、下划线、连字符，1–63 位。
// 点不能连续出现，也不能放在开头和结尾：a..b、.a、a. 这类名字容易看错，也不像 Java 包名和类名的写法。
func ValidName(name string) bool {
	if len(name) == 0 || len(name) > 63 || name[0] == '.' || name[len(name)-1] == '.' || strings.Contains(name, "..") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// ValidJobName 判断任务名和应用名是否合法。
func ValidJobName(name string) bool { return ValidName(name) }

// ValidAdminUser 判断管理员用户名是否合法：不可为空，不可包含空白字符。
func ValidAdminUser(name string) bool { return CheckAdminUser(name) == nil }

// CheckAdminUser 检查管理员用户名，不合法时返回原因。字符不限（支持中文、符号），
// 长度仅受存储列的宽度限制。
func CheckAdminUser(name string) error {
	if len(name) > MaxAdminUserBytes {
		return fmt.Errorf("长度超过限制：最多 %d 字节，当前 %d 字节", MaxAdminUserBytes, len(name))
	}
	return checkAccount(name)
}

// CheckPassword 检查密码：不可为空，不可包含空白字符。长度不限。
func CheckPassword(password string) error { return checkAccount(password) }

// checkAccount 是管理员用户名和密码共用的规则：不可为空，不可包含空白字符（空格、制表符、换行均属空白字符）。
func checkAccount(s string) error {
	if s == "" {
		return errors.New("不可为空")
	}
	n := 0
	for _, r := range s {
		n++
		if unicode.IsSpace(r) {
			return fmt.Errorf("不可包含空白字符：第 %d 个字符为 %q", n, string(r))
		}
	}
	return nil
}
