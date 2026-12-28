// Package config 读取并校验 job-center 的配置。
//
// 配置可以写在一份 YAML 文件里，也可以用环境变量给，两样都给时环境变量优先：
//
//	job-center -c /etc/job-center/config.yaml          读这个文件（照 config.example.yaml 写）
//	JOB_CENTER_ADMIN_PASSWORD=… JOB_CENTER_EXECUTOR_TOKEN=… ./job-center
//	                                                  不带 -c：先找启动目录下的 config.yaml，再找
//	                                                  /etc/job-center/config.yaml，都没有就只用环境变量
//
// 文件里的项和环境变量一一对应：admin_password 对应 JOB_CENTER_ADMIN_PASSWORD，log.level 对应 JOB_CENTER_LOG_LEVEL。
// 写错的项名、重复的项、不合法的值都在启动时报出来，不会悄悄用默认值。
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
	"time"

	"github.com/goccy/go-yaml"
)

// 不带 -c 启动时依次找这两个配置文件；都没有就只用环境变量。SystemFile 是容器镜像里约定的挂载位置。
const (
	DefaultFile = "config.yaml"
	SystemFile  = "/etc/job-center/config.yaml"
)

// EnvPrefix 是环境变量名的前缀：项名换成大写，前面加上它。
const EnvPrefix = "JOB_CENTER_"

// 文件和环境变量里都没写的项用的默认值。
const (
	defaultAddress         = ":8080"
	defaultDatabase        = "sqlite://data/job-center.db"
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

	// File 是读到的配置文件的路径；没有用配置文件（全靠环境变量）时是空串。
	File string
	// Env 是这次盖上去的环境变量名，逗号隔开；一个都没有时是空串。只有名字，不带值。
	Env string
}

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
			return file{}, fmt.Errorf("找不到配置文件 %s：照 config.example.yaml 写一份；或者不用配置文件，全部用环境变量给（%sADMIN_PASSWORD 这样）", path, EnvPrefix)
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
	return f.build()
}

// build 把 file 变成 Config 并校验。
func (f file) build() (*Config, error) {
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

	// 这一项的值是哪个环境变量给的；env 是「项名 → 变量名」，applied 是按先后排的变量名。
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

// applyEnv 把设置过的环境变量盖到 f 上。变量名是 EnvPrefix 加上项名的大写：admin_password 对应
// JOB_CENTER_ADMIN_PASSWORD，log.level、log.format 对应 JOB_CENTER_LOG_LEVEL、JOB_CENTER_LOG_FORMAT。
// 值是空串或者只有空白的环境变量当作没设。
func (f *file) applyEnv(get lookup) error {
	if f.env == nil {
		f.env = map[string]string{}
	}
	set := func(key, name, value string) {
		f.env[key] = EnvPrefix + name
		f.applied = append(f.applied, EnvPrefix+name)
	}
	text := func(key, name string, dst *string) {
		if v, ok := get(EnvPrefix + name); ok && strings.TrimSpace(v) != "" {
			*dst = v
			set(key, name, v)
		}
	}
	boolean := func(key, name string, dst *bool) error {
		v, ok := get(EnvPrefix + name)
		if !ok || strings.TrimSpace(v) == "" {
			return nil
		}
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("%s%s 取值非法: %q（写 true 或者 false）", EnvPrefix, name, v)
		}
		*dst = b
		set(key, name, v)
		return nil
	}

	text("address", "ADDRESS", &f.Address)
	text("timezone", "TIMEZONE", &f.Timezone)
	text("database", "DATABASE", &f.Database)
	text("admin_user", "ADMIN_USER", &f.AdminUser)
	text("admin_password", "ADMIN_PASSWORD", &f.AdminPassword)
	text("executor_token", "EXECUTOR_TOKEN", &f.ExecutorToken)
	text("access_token_ttl", "ACCESS_TOKEN_TTL", &f.AccessTokenTTL)
	text("refresh_token_ttl", "REFRESH_TOKEN_TTL", &f.RefreshTokenTTL)
	text("log.level", "LOG_LEVEL", &f.Log.Level)
	text("log.format", "LOG_FORMAT", &f.Log.Format)
	if err := boolean("auto_create", "AUTO_CREATE", &f.AutoCreate); err != nil {
		return err
	}
	if err := boolean("trust_proxy", "TRUST_PROXY", &f.TrustProxy); err != nil {
		return err
	}
	if v, ok := get(EnvPrefix + "RETENTION_DAYS"); ok && strings.TrimSpace(v) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("%sRETENTION_DAYS 取值非法: %q（写 1–3650 的整数）", EnvPrefix, v)
		}
		f.RetentionDays = &n
		set("retention_days", "RETENTION_DAYS", v)
	}
	return nil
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
	// 数据库不写：启动目录下的 SQLite 文件（容器里就是 /data 卷）。路径按启动时所在的目录算，见 ParseDatabase
	if c.Database == "" {
		c.Database = defaultDatabase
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
		return nil, fmt.Errorf("%s %w", f.name("access_token_ttl"), err)
	}
	if c.RefreshTokenTTL, err = duration(f.RefreshTokenTTL, defaultRefreshTokenTTL); err != nil {
		return nil, fmt.Errorf("%s %w", f.name("refresh_token_ttl"), err)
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
	unknownField = regexp.MustCompile(`^unknown field "([^"]+)"`)
	days         = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*d$`)
)

// readable 把解析器的报错改成人话，并带上出错的那一行。解析器的报错形如 `[3:5] unknown field "x"`，方括号里是行列号。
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
