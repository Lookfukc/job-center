// Package config 读取并校验 job-center 的配置文件。
//
// 配置只来自一个 YAML 文件，不读环境变量：启动时用 -c 指定文件，不带参数就读启动目录下的 config.yaml。
// 文件里的项和 Config 的字段一一对应，带注释的样例见仓库根目录的 config.example.yaml。
// 写错的项名、重复的项都会在启动时报出来并带上行号，不会悄悄用默认值。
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
	"syscall"
	"time"

	"github.com/goccy/go-yaml"
)

// DefaultFile 是不带 -c 启动时读的配置文件，相对于启动时所在的目录。
const DefaultFile = "config.yaml"

// 文件里没写的项用的默认值。
const (
	defaultAddress         = ":8080"
	defaultAccessTokenTTL  = 2 * time.Hour
	defaultRefreshTokenTTL = 7 * 24 * time.Hour
	defaultRetentionDays   = 30
	defaultLogLevel        = "info"
	defaultLogFormat       = "text"
)

// Config 是 job-center 的运行配置。
type Config struct {
	Address         string        // HTTP 监听地址。控制台页面、管理接口、执行器接入接口都在这一个口上
	Timezone        string        // 时区名（如 Asia/Shanghai），时间表按它计算。空表示沿用进程自己的时区
	Database        string        // 数据库地址。开头的类型名（sqlite、mysql、postgres）决定用哪一种，见 ParseDatabase
	AdminUser       string        // 管理员用户名，一律按小写存。只在库里一个管理员都没有时，用它创建第一个管理员
	AdminPassword   string        // 管理员密码，同上。用户名和密码都只要求不为空、不含空白字符
	ExecutorToken   string        // 执行器接入令牌。执行器调用中心、中心调用执行器时都要带上，两边设成同一个值
	AutoCreate      bool          // 是否按执行器上报的任务清单自动建档
	TrustProxy      bool          // 中心在反向代理后面时打开：日志和登录记录里的来源地址按 X-Forwarded-For 取
	AccessTokenTTL  time.Duration // 访问令牌的有效期
	RefreshTokenTTL time.Duration // 刷新令牌的有效期
	RetentionDays   int           // 执行记录和执行日志的保留天数
	LogLevel        string        // 日志级别：debug、info、warn、error
	LogFormat       string        // 日志格式：text、json
}

// Load 读取 path 这个配置文件并校验。
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("找不到配置文件 %s：把 config.example.yaml 复制成一份改好，用 -c 指定它，或者放到启动目录下叫 %s", path, DefaultFile)
		}
		if errors.Is(err, syscall.EISDIR) {
			// 挂载进容器时宿主机上还没有这个文件，Docker 会在它的位置放一个目录
			return nil, fmt.Errorf("读不了配置文件 %s：它是个目录，多半是挂载进容器时宿主机上还没有这个文件。先照 config.example.yaml 写好再启动", path)
		}
		return nil, fmt.Errorf("读不了配置文件 %s: %w", path, err)
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("配置文件 %s 有问题: %w", path, err)
	}
	return c, nil
}

// Parse 把配置文件的内容解析成 Config 并校验。
func Parse(data []byte) (*Config, error) {
	var f file
	if err := yaml.NewDecoder(bytes.NewReader(data), yaml.Strict()).Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("配置文件是空的")
		}
		return nil, readable(data, err)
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

// file 是配置文件里的样子。时长先读成字符串再解析，报错时能带上原文；
// retention_days 用指针是为了分清「没写」和「写了 0」。
type file struct {
	Address         string `yaml:"address"`
	Timezone        string `yaml:"timezone"`
	Database        string `yaml:"database"`
	AdminUser       string `yaml:"admin_user"`
	AdminPassword   string `yaml:"admin_password"`
	ExecutorToken   string `yaml:"executor_token"`
	AutoCreate      bool   `yaml:"auto_create"`
	TrustProxy      bool   `yaml:"trust_proxy"`
	AccessTokenTTL  string `yaml:"access_token_ttl"`
	RefreshTokenTTL string `yaml:"refresh_token_ttl"`
	RetentionDays   *int   `yaml:"retention_days"`
	Log             struct {
		Level  string `yaml:"level"`
		Format string `yaml:"format"`
	} `yaml:"log"`
}

// config 把读进来的值变成运行配置：没写的项补上默认值。
func (f file) config() (*Config, error) {
	c := &Config{
		Address:       strings.TrimSpace(f.Address),
		Timezone:      strings.TrimSpace(f.Timezone),
		Database:      strings.TrimSpace(f.Database),
		AdminUser:     strings.ToLower(f.AdminUser), // 不去首尾空白：带了空白就按规则报错，不悄悄改掉
		AdminPassword: f.AdminPassword,
		ExecutorToken: f.ExecutorToken,
		AutoCreate:    f.AutoCreate,
		TrustProxy:    f.TrustProxy,
		RetentionDays: defaultRetentionDays,
		LogLevel:      strings.ToLower(strings.TrimSpace(f.Log.Level)),
		LogFormat:     strings.ToLower(strings.TrimSpace(f.Log.Format)),
	}
	if c.Address == "" {
		c.Address = defaultAddress
	}
	if c.LogLevel == "" {
		c.LogLevel = defaultLogLevel
	}
	if c.LogFormat == "" {
		c.LogFormat = defaultLogFormat
	}
	if f.RetentionDays != nil {
		c.RetentionDays = *f.RetentionDays
	}

	var err error
	if c.AccessTokenTTL, err = duration(f.AccessTokenTTL, defaultAccessTokenTTL); err != nil {
		return nil, fmt.Errorf("access_token_ttl %w", err)
	}
	if c.RefreshTokenTTL, err = duration(f.RefreshTokenTTL, defaultRefreshTokenTTL); err != nil {
		return nil, fmt.Errorf("refresh_token_ttl %w", err)
	}
	return c, nil
}

// Location 返回配置的时区。没写时返回 nil，表示沿用进程自己的时区。
func (c *Config) Location() (*time.Location, error) {
	if c.Timezone == "" {
		return nil, nil
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return nil, fmt.Errorf("timezone 取值非法: %q（写成 Asia/Shanghai 这样的时区名）", c.Timezone)
	}
	return loc, nil
}

var (
	position     = regexp.MustCompile(`^\[(\d+):\d+\]\s*(.*)$`)
	unknownKey   = regexp.MustCompile(`^unknown field "([^"]+)"$`)
	duplicateKey = regexp.MustCompile(`^mapping key "([^"]+)" already defined at \[(\d+):\d+\]$`)
	typeMismatch = regexp.MustCompile(`^cannot unmarshal .* into Go struct field [\w.]*\.(\w+) of type (.+)$`)
	days         = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*d$`)
)

// secrets 是不能在报错里原样带出来的项：报错会打到标准错误和容器日志里。
var secrets = []string{"admin_password", "executor_token", "database"}

// readable 把解析器的报错改成人话，并带上出错的那一行。解析器的报错形如 `[3:5] unknown field "x"`，方括号里是行列号。
// 解析器附带的原文不带出来：它的前后几行里可能有密码。
func readable(data []byte, err error) error {
	msg := strings.TrimSpace(yaml.FormatError(err, false, false))
	m := position.FindStringSubmatch(msg)
	if m == nil {
		return errors.New(msg)
	}
	line, text := m[1], m[2]
	if key := unknownKey.FindStringSubmatch(text); key != nil {
		return fmt.Errorf("第 %s 行有一项不认识: %s（每一项的名字见 config.example.yaml）", line, key[1])
	}
	if dup := duplicateKey.FindStringSubmatch(text); dup != nil {
		return fmt.Errorf("第 %s 行的 %s 重复了：第 %s 行已经写过一次，留一行就行", line, dup[1], dup[2])
	}
	if bad := typeMismatch.FindStringSubmatch(text); bad != nil {
		return fmt.Errorf("第 %s 行的写法不对: %s（这一项应当是%s）", line, source(data, line), wantText(bad[2]))
	}
	return fmt.Errorf("第 %s 行写错了: %s", line, text)
}

// source 取出第 line 行的原文；是密码、令牌、数据库地址的，只带上项名。
func source(data []byte, line string) string {
	lines := strings.Split(string(data), "\n")
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(lines) {
		return ""
	}
	text := strings.TrimSpace(lines[n-1])
	for _, key := range secrets {
		if strings.HasPrefix(text, key+":") {
			return key + ": ***"
		}
	}
	return text
}

// wantText 把解析器报的 Go 类型换成配置文件里该写的样子。
func wantText(gotype string) string {
	switch strings.TrimPrefix(gotype, "*") {
	case "int":
		return "整数"
	case "bool":
		return " true 或 false"
	case "string":
		return "一段文字"
	}
	return gotype
}

// duration 解析写成字符串的时长（30m、2h、7d 这样）。没写就用 def。
func duration(text string, def time.Duration) (time.Duration, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return def, nil
	}
	bad := fmt.Errorf("取值非法: %q（写成 30m、2h、7d 这类时长）", text)
	if m := days.FindStringSubmatch(text); m != nil {
		d, err := strconv.ParseFloat(m[1], 64)
		if err != nil || d <= 0 {
			return 0, bad
		}
		return time.Duration(d * 24 * float64(time.Hour)), nil
	}
	d, err := time.ParseDuration(text)
	if err != nil || d <= 0 {
		return 0, bad
	}
	return d, nil
}
