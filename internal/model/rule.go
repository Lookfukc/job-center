package model

import "fmt"

// UserNameRule 是管理员用户名的规则，用在报错信息里。
const UserNameRule = "字母、数字、点、下划线、连字符，1–63 位"

// PasswordRule 是密码长度的规则，用在报错信息里。
const PasswordRule = "8–72 字节"

// ValidUserName 判断用户名合不合法：字母、数字、点、下划线、连字符，1–63 位。
func ValidUserName(name string) bool {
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

// CheckPassword 判断密码的长度合不合法。上限 72 字节是 bcrypt 的限制，超出的部分它不会参与计算。
func CheckPassword(password string) error {
	if n := len(password); n < 8 || n > 72 {
		return fmt.Errorf("长度是 %d 字节，应是%s", n, PasswordRule)
	}
	return nil
}

// ValidJobName 判断任务名和应用名合不合法：字母、数字、点、下划线、连字符，1–63 位。
func ValidJobName(name string) bool { return ValidUserName(name) }
