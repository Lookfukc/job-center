// Package config 读取并校验 job-center 的配置。
//
// 配置可以写在一份 YAML 文件里，也可以用环境变量给，两样都给时环境变量优先：
//
//	job-center -c /etc/job-center/config.yaml          读这个文件（照 config.example.yaml 写）
//	JOB_CENTER_EXECUTOR_TOKEN=… ./job-center           不带 -c：先找启动目录下的 config.yaml，再找
//	                                                  /etc/job-center/config.yaml，都没有就只用环境变量
//
// 中心的配置只有六项：监听地址、数据库地址、管理员账号和密码、执行器接入令牌，以及可选的对外访问地址。
// 其中执行器接入令牌必须给；数据库地址不写就是启动目录下的 SQLite 文件（容器里是 /data 卷），只跑一份中心时够用，
// 要跑多份中心就换成 MySQL 或 PostgreSQL（多份中心必须共用同一个数据库）；其余不写就用默认值。
// 自动建档、时区、日志级别、执行记录保留天数这些跟着业务程序走，写在业务程序的执行器配置里，中心这里不认。
//
// 文件里的项和环境变量一一对应：admin_password 对应 JOB_CENTER_ADMIN_PASSWORD。写错的项名、重复的项、不合法的值
// 都在启动时报出来，不会悄悄用默认值。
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

// 不带 -c 启动时依次找这两个配置文件；都没有就只用环境变量。SystemFile 是容器镜像里约定的挂载位置。
const (
	DefaultFile = "config.yaml"
	SystemFile  = "/etc/job-center/config.yaml"
)

// EnvPrefix 是环境变量名的前缀：项名换成大写，前面加上它。
const EnvPrefix = "JOB_CENTER_"

// 文件和环境变量里都没写的项用的默认值。defaultDatabase 是启动目录下的 SQLite 文件（容器里是 /data 卷）。
const (
	defaultAddress        = ":8080"
	defaultDatabase       = "sqlite://data/job-center.db"
	defaultAdminUser      = "admin"
	defaultAdminPassword  = "admin"
	minExecutorTokenBytes = 16
)

// Config 是 job-center 的运行配置。
type Config struct {
	Address       string // HTTP 监听地址。控制台页面、管理接口、执行器接入接口都在这一个口上
	PublicURL     string // 中心对外的访问地址，可选，只在启动日志里打印给人看。不写就按监听地址推一个；在容器里推不出宿主机的地址和映射过去的端口
	Database      string // 数据库地址。不写就是启动目录下的 SQLite 文件。开头的类型名（sqlite、mysql、postgres）决定用哪一种，见 ParseDatabase
	AdminUser     string // 管理员用户名，一律按小写存。只在库里一个管理员都没有时，用它创建第一个管理员
	AdminPassword string // 管理员密码，同上。用户名和密码都只要求不为空、不含空白字符
	ExecutorToken string // 执行器接入令牌。执行器调用中心、中心调用执行器时都要带上，两边设成同一个值

	// File 是读到的配置文件的路径；没有用配置文件（全靠环境变量）时是空串。
	File string
	// Env 是这次盖上去的环境变量名，逗号隔开；一个都没有时是空串。只有名字，不带值。
	Env string
}

// DefaultAdminPassword 是没设置管理员密码时用的那个。
const DefaultAdminPassword = defaultAdminPassword

// Load 定出运行配置：path 不是空串就读这个文件（没有就报错）；不然先找启动目录下的 config.yaml，
// 再找 /etc/job-center/config.yaml，都没有就不用配置文件。读到文件之后，设置过的环境变量再盖上去，最后校验。
func Load(path string) (*Config, error) {
	return load(path, os.LookupEnv)
}

// lookup 读一个环境变量：没设返回 ("", false)。平时是 os.LookupEnv，测试换成自己的。
type lookup func(string) (string, bool)

// load 是 Load 的本体，环境变量从 get 读。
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

// blame 在只用了配置文件、没有环境变量参与时，给报错带上文件的路径，好知道该改哪一份。
func blame(found string, f file, err error) error {
	if found == "" || len(f.applied) > 0 {
		return err
	}
	return fmt.Errorf("配置文件 %s 有问题: %w", found, err)
}

// find 找到配置文件并解析（不校验），返回解析结果和它的路径；path 是空串又都没找到时，两者都是零值。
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
			return file{}, "", fmt.Errorf("读不了配置文件 %s: %w", candidate, err)
		}
		f, err := parseFile(data)
		if err != nil {
			return file{}, "", fmt.Errorf("配置文件 %s 有问题: %w", candidate, err)
		}
		return f, candidate, nil
	}
	return file{}, "", nil
}

// readFile 读 path 这个配置文件并解析（不校验）。
func readFile(path string) (file, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return file{}, fmt.Errorf("找不到配置文件 %s：照 config.example.yaml 写一份；或者不用配置文件，全部用环境变量给（%sEXECUTOR_TOKEN 这样）", path, EnvPrefix)
		}
		return file{}, fmt.Errorf("读不了配置文件 %s: %w", path, err)
	}
	f, err := parseFile(data)
	if err != nil {
		return file{}, fmt.Errorf("配置文件 %s 有问题: %w", path, err)
	}
	return f, nil
}

// Parse 把配置文件的内容解析成 Config 并校验。不看环境变量。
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

// parseFile 只做 YAML 解析：不补默认值，不校验。
func parseFile(data []byte) (file, error) {
	var f file
	if err := yaml.NewDecoder(bytes.NewReader(data), yaml.Strict()).Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return f, errors.New("配置文件是空的")
		}
		return f, readable(data, err)
	}
	return f, nil
}

// file 是配置文件里的样子。
type file struct {
	Address       string `yaml:"address"`
	PublicURL     string `yaml:"public_url"`
	Database      string `yaml:"database"`
	AdminUser     string `yaml:"admin_user"`
	AdminPassword string `yaml:"admin_password"`
	ExecutorToken string `yaml:"executor_token"`

	// env 是「项名 → 给了值的变量名」，applied 是按先后排的变量名。
	env     map[string]string
	applied []string
}

// name 是报错时用的名字：值来自环境变量就写变量名，不然写配置文件里的项名。
func (f file) name(key string) string {
	if v, ok := f.env[key]; ok {
		return v
	}
	return key
}

// applyEnv 把设置过的环境变量盖到 f 上：admin_password 对应 JOB_CENTER_ADMIN_PASSWORD。
// 值是空串或者只有空白的环境变量当作没设。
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
	text("public_url", "PUBLIC_URL", &f.PublicURL)
	text("database", "DATABASE", &f.Database)
	text("admin_user", "ADMIN_USER", &f.AdminUser)
	text("admin_password", "ADMIN_PASSWORD", &f.AdminPassword)
	text("executor_token", "EXECUTOR_TOKEN", &f.ExecutorToken)
	return nil
}

// config 把读进来的值变成运行配置：没写的项补上默认值。
func (f file) config() (*Config, error) {
	c := &Config{
		Address:       strings.TrimSpace(f.Address),
		PublicURL:     strings.TrimRight(strings.TrimSpace(f.PublicURL), "/"),
		Database:      strings.TrimSpace(f.Database),
		AdminUser:     f.AdminUser, // 不去首尾空白、不转小写：带了空白就按规则报错，不悄悄改掉
		AdminPassword: f.AdminPassword,
		ExecutorToken: f.ExecutorToken,
	}
	if c.Address == "" {
		c.Address = defaultAddress
	}
	// 数据库不写：启动目录下的 SQLite 文件。相对路径按启动时所在的目录算，见 ParseDatabase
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
	// 解析器的报错第一行形如 `[3:5] unknown field "x"`，方括号里是行列号；后面几行是它附带的原文片段，这里只取第一行
	position     = regexp.MustCompile(`^\[(\d+):\d+\]\s*([^\n]*)`)
	unknownField = regexp.MustCompile(`^unknown field "([^"]+)"`)
)

// readable 把解析器的报错改成人话，并带上出错的那一行。
func readable(data []byte, err error) error {
	msg := err.Error()
	m := position.FindStringSubmatch(msg)
	if m == nil {
		return errors.New(msg)
	}
	line, text := m[1], m[2]
	if key := unknownField.FindStringSubmatch(text); key != nil {
		return fmt.Errorf("第 %s 行有一项不认识: %s（每一项的名字见 config.example.yaml）", line, key[1])
	}
	lines := strings.Split(string(data), "\n")
	if n, err := strconv.Atoi(line); err == nil && n >= 1 && n <= len(lines) && strings.TrimSpace(lines[n-1]) != "" {
		return fmt.Errorf("第 %s 行写错了: %s（%s）", line, text, strings.TrimSpace(lines[n-1]))
	}
	return fmt.Errorf("第 %s 行写错了: %s", line, text)
}
