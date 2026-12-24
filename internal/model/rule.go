package model

import (
	"errors"
	"fmt"
	"unicode"
)

// NameRule 是应用名、任务名的规则，用在报错信息里。
const NameRule = "字母、数字、点、下划线、连字符，1–63 位"

// AccountRule 是管理员用户名和密码的规则，用在报错信息里。
const AccountRule = "不能为空，不能包含空白字符"

// MaxAdminUserBytes 是管理员用户名最多的字节数：存用户名的列和执行记录里记「操作人」的列都这么宽。
const MaxAdminUserBytes = 63

// ValidName 判断应用名、任务名合不合法：字母、数字、点、下划线、连字符，1–63 位。
func ValidName(name string) bool {
	if len(name) == 0 || len(name) > 63 {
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

// ValidJobName 判断任务名和应用名合不合法。
func ValidJobName(name string) bool { return ValidName(name) }

// ValidAdminUser 判断管理员用户名合不合法：不能为空，不能包含空白字符。
func ValidAdminUser(name string) bool { return CheckAdminUser(name) == nil }

// CheckAdminUser 检查管理员用户名，不合法时说明原因。字符和长度都不限（中文、符号都行），
// 只有存放的那一列有多宽是硬的。
func CheckAdminUser(name string) error {
	if len(name) > MaxAdminUserBytes {
		return fmt.Errorf("最长 %d 字节，现在是 %d 字节", MaxAdminUserBytes, len(name))
	}
	return checkAccount(name)
}

// CheckPassword 检查密码：不能为空，不能包含空白字符。长度不限。
func CheckPassword(password string) error { return checkAccount(password) }

// checkAccount 是管理员用户名和密码共同的规则：不能为空，不能包含空白字符（空格、制表符、换行都算）。
func checkAccount(s string) error {
	if s == "" {
		return errors.New("不能为空")
	}
	n := 0
	for _, r := range s {
		n++
		if unicode.IsSpace(r) {
			return fmt.Errorf("不能包含空白字符：第 %d 个字符是 %q", n, string(r))
		}
	}
	return nil
}
