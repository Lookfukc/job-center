// Package config 读取并校验 job-center 的配置。
//
// 配置可写在 YAML 文件中，也可通过环境变量提供；两者同时存在时环境变量优先：
//
//	job-center -c /etc/job-center/config.yaml          读取该文件（参照 config.example.yaml 编写）
//	JOB_CENTER_EXECUTOR_TOKEN=… ./job-center           不带 -c：依次查找启动目录下的 config.yaml 与
//	                                                  /etc/job-center/config.yaml，均不存在时仅使用环境变量
//
// 中心的配置共五项：监听地址、数据库地址、管理员账号和密码、执行器令牌，
// 其中执行器令牌必须提供；数据库地址未指定时为启动目录下的 SQLite 文件（容器中为 /data 卷），仅运行单个中心实例时适用，
// 运行多个中心实例时须改用 MySQL 或 PostgreSQL（多个中心实例必须共用同一个数据库）；其余项未指定时使用默认值。
// 自动注册、时区、日志级别、执行记录保留天数由业务程序决定，写在业务程序的执行器配置中，中心不读取这些项。
//
// 文件中的项与环境变量一一对应：admin_password 对应 JOB_CENTER_ADMIN_PASSWORD。错误的项名、重复的项、不合法的值
// 均在启动时报错，不会静默使用默认值。
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

// 不带 -c 启动时依次查找这两个配置文件；均不存在时仅使用环境变量。SystemFile 是容器镜像中约定的挂载位置。
const (
	DefaultFile = "config.yaml"
	SystemFile  = "/etc/job-center/config.yaml"
)

// EnvPrefix 是环境变量名的前缀：项名转为大写并加此前缀。
const EnvPrefix = "JOB_CENTER_"

// 文件和环境变量中均未指定的项所用的默认值。defaultDatabase 是启动目录下的 SQLite 文件（容器中为 /data 卷）。
const (
	defaultAddress        = ":8080"
	defaultDatabase       = "sqlite://data/job-center.db"
	defaultAdminUser      = "admin"
	defaultAdminPassword  = "admin"
	minExecutorTokenBytes = 16
)

// Config 是 job-center 的运行配置。
type Config struct {
	Address       string // HTTP 监听地址。控制台页面、管理接口、执行器接入接口共用该地址。
	Database      string // 数据库地址。未指定时为启动目录下的 SQLite 文件。开头的类型名（sqlite、mysql、postgres）决定数据库类型，见 ParseDatabase。
	AdminUser     string // 管理员用户名，统一按小写保存。仅在库中没有任何管理员时用于创建第一个管理员。
	AdminPassword string // 管理员密码，同上。用户名和密码均只要求非空且不含空白字符。
	ExecutorToken string // 执行器令牌。执行器调用中心、中心调用执行器时均须携带，两端设置为同一个值。

	// File 是所读取配置文件的路径；未使用配置文件（仅用环境变量）时为空串。
	File string
	// Env 是本次生效的环境变量名，以逗号分隔；一个都没有时为空串。仅含名称，不含值。
	Env string
}

// DefaultAdminPassword 是未设置管理员密码时使用的默认值。
const DefaultAdminPassword = defaultAdminPassword

// Load 生成运行配置：path 非空时读取该文件（不存在则报错）；否则依次查找启动目录下的 config.yaml、
// /etc/job-center/config.yaml，均不存在时不使用配置文件。读取文件后，已设置的环境变量覆盖对应项，最后校验。
func Load(path string) (*Config, error) {
	return load(path, os.LookupEnv)
}

// lookup 读取一个环境变量：未设置时返回 ("", false)。通常为 os.LookupEnv，测试中替换为自定义实现。
type lookup func(string) (string, bool)

// load 是 Load 的实现，环境变量通过 get 读取。
func load(path string, get lookup) (*Config, error) {
	f, found, err := find(path)
	if err != nil {
		return nil, err
	}
	f.env = map[string]string{}
	if err := f.applyEnv(get); err != nil {
		return nil, err
	}
	c, err := f.config()
	if err != nil {
		return nil, blame(found, f, err)
	}
	if err := c.Validate(); err != nil {
		return nil, blame(found, f, err)
	}
	c.File, c.Env = found, strings.Join(f.applied, ",")
	return c, nil
}

// blame 在仅使用配置文件、无环境变量参与时，为错误附上文件路径，便于定位需修改的文件。
func blame(found string, f file, err error) error {
	if found == "" || len(f.applied) > 0 {
		return err
	}
	return fmt.Errorf("配置文件 %s 无效: %w", found, err)
}

// find 查找并解析配置文件（不校验），返回解析结果及其路径；path 为空且均未找到时，两者均为零值。
func find(path string) (file, string, error) {
	if path != "" {
		f, err := readFile(path)
		return f, path, err
	}
	for _, candidate := range []string{DefaultFile, SystemFile} {
		data, err := os.ReadFile(candidate)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return file{}, "", fmt.Errorf("无法读取配置文件 %s: %w", candidate, err)
		}
		f, err := parseFile(data)
		if err != nil {
			return file{}, "", fmt.Errorf("配置文件 %s 无效: %w", candidate, err)
		}
		return f, candidate, nil
	}
	return file{}, "", nil
}

// readFile 读取并解析 path 所指的配置文件（不校验）。
func readFile(path string) (file, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return file{}, fmt.Errorf("找不到配置文件 %s：参照 config.example.yaml 创建配置文件；或不使用配置文件，全部通过环境变量提供（如 %sEXECUTOR_TOKEN）", path, EnvPrefix)
		}
		return file{}, fmt.Errorf("无法读取配置文件 %s: %w", path, err)
	}
	f, err := parseFile(data)
	if err != nil {
		return file{}, fmt.Errorf("配置文件 %s 无效: %w", path, err)
	}
	return f, nil
}

// Parse 将配置文件内容解析为 Config 并校验。不读取环境变量。
func Parse(data []byte) (*Config, error) {
	f, err := parseFile(data)
	if err != nil {
		return nil, err
	}
	c, err := f.config()
	if err != nil {
		return nil, err
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// parseFile 仅执行 YAML 解析：不补充默认值，不校验。
func parseFile(data []byte) (file, error) {
	var f file
	if err := yaml.NewDecoder(bytes.NewReader(data), yaml.Strict()).Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return f, errors.New("配置文件为空")
		}
		return f, readable(data, err)
	}
	return f, nil
}

// file 是配置文件的原始内容结构。
type file struct {
	Address       string `yaml:"address"`
	Database      string `yaml:"database"`
	AdminUser     string `yaml:"admin_user"`
	AdminPassword string `yaml:"admin_password"`
	ExecutorToken string `yaml:"executor_token"`

	// env 是「项名 → 提供了值的变量名」的映射，applied 是按生效顺序排列的变量名。
	env     map[string]string
	applied []string
}

// name 返回报错时使用的名称：值来自环境变量时为变量名，否则为配置文件中的项名。
func (f file) name(key string) string {
	if v, ok := f.env[key]; ok {
		return v
	}
	return key
}

// applyEnv 将已设置的环境变量覆盖到 f 上：admin_password 对应 JOB_CENTER_ADMIN_PASSWORD。
// 值为空串或仅含空白的环境变量视为未设置。
func (f *file) applyEnv(get lookup) error {
	if f.env == nil {
		f.env = map[string]string{}
	}
	text := func(key, name string, dst *string) {
		if v, ok := get(EnvPrefix + name); ok && strings.TrimSpace(v) != "" {
			*dst = v
			f.env[key] = EnvPrefix + name
			f.applied = append(f.applied, EnvPrefix+name)
		}
	}
	text("address", "ADDRESS", &f.Address)
	text("database", "DATABASE", &f.Database)
	text("admin_user", "ADMIN_USER", &f.AdminUser)
	text("admin_password", "ADMIN_PASSWORD", &f.AdminPassword)
	text("executor_token", "EXECUTOR_TOKEN", &f.ExecutorToken)
	return nil
}

// config 将读取的值转换为运行配置：未指定的项补充默认值。
func (f file) config() (*Config, error) {
	c := &Config{
		Address:       strings.TrimSpace(f.Address),
		Database:      strings.TrimSpace(f.Database),
		AdminUser:     f.AdminUser, // 不去除首尾空白、不转小写：含空白时按规则报错，不静默修改
		AdminPassword: f.AdminPassword,
		ExecutorToken: f.ExecutorToken,
	}
	if c.Address == "" {
		c.Address = defaultAddress
	}
	// 数据库未指定时为启动目录下的 SQLite 文件。相对路径按启动时所在目录解析，见 ParseDatabase。
	if c.Database == "" {
		c.Database = defaultDatabase
	}
	if strings.TrimSpace(c.AdminUser) == "" {
		c.AdminUser = defaultAdminUser
	}
	if c.AdminPassword == "" {
		c.AdminPassword = defaultAdminPassword
	}
	c.AdminUser = strings.ToLower(c.AdminUser)
	return c, nil
}

var (
	// 解析器的报错第一行形如 `[3:5] unknown field "x"`，方括号内为行列号；其后几行为附带的原文片段，此处仅取第一行
	position     = regexp.MustCompile(`^\[(\d+):\d+\]\s*([^\n]*)`)
	unknownField = regexp.MustCompile(`^unknown field "([^"]+)"`)
)

// readable 将解析器的报错转换为可读文字，并附上出错的行。
func readable(data []byte, err error) error {
	msg := err.Error()
	m := position.FindStringSubmatch(msg)
	if m == nil {
		return errors.New(msg)
	}
	line, text := m[1], m[2]
	if key := unknownField.FindStringSubmatch(text); key != nil {
		return fmt.Errorf("第 %s 行有无法识别的项: %s（项名见 config.example.yaml）", line, key[1])
	}
	lines := strings.Split(string(data), "\n")
	if n, err := strconv.Atoi(line); err == nil && n >= 1 && n <= len(lines) && strings.TrimSpace(lines[n-1]) != "" {
		return fmt.Errorf("第 %s 行格式错误: %s（%s）", line, text, strings.TrimSpace(lines[n-1]))
	}
	return fmt.Errorf("第 %s 行格式错误: %s", line, text)
}
