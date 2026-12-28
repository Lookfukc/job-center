package jobcenter

import (
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 配置文件里 job-center 这一段的键名（规范形式，和 canonical 的结果一致）。和 Spring Boot Starter 的配置项同名；
// 大小写、连字符、下划线不敏感，见 ConfigFromMap。
const (
	keyServer     = "server"
	keyApp        = "app"
	keyToken      = "token"
	keyAddress    = "address"
	keyPort       = "port"
	keyBind       = "bind"
	keyAdvertise  = "advertise"
	keyName       = "instancename" // 配置里写 instance-name
	keyVersion    = "version"
	keyAppVersion = "appversion"      // 配置里写 app-version
	keyTimeout    = "shutdowntimeout" // 配置里写 shutdown-timeout
	keyEnabled    = "enabled"

	keyAutoCreate = "autocreate" // 配置里写 auto-create
	keyTimezone   = "timezone"
	keyRetention  = "retentiondays" // 配置里写 retention-days
	keyLogLevel   = "loglevel"      // 配置里写 log-level
	keyLog        = "log"           // 分一层写：log: { level: debug }
)

// configKeys 是配置段里认识的全部键（文档里的写法），报错时列出来。
var configKeys = []string{
	"server", "app", "token", "address", "port", "bind", "advertise", "instance-name", "version", "shutdown-timeout", "enabled",
	"auto-create", "timezone", "retention-days", "log-level",
}

// defaultPort 是配置里只写了 bind、没写 port 时的端口，和监听地址整个不写时一样。
const defaultPort = 9700

// ConfigFromMap 用程序配置文件里 job-center 这一段填 Config，没写的项留空（交给 New 填默认值）。
//
// m 是程序自己的配置库解析好之后的那一段。格式不限，只要解析出来是「键 → 值」的表：
//
//	# config.yaml                       # config.toml
//	job-center:                         [job-center]
//	  server: http://job-center:8080     server = "http://job-center:8080"
//	  app: orders                        app    = "orders"
//	  token: 执行器接入令牌               token  = "执行器接入令牌"
//
//	var file struct {
//		JobCenter map[string]any `yaml:"job-center"` // TOML 的 tag 是 `toml:"job-center"`
//	}
//	if err := yaml.Unmarshal(data, &file); err != nil {
//		log.Fatal(err)
//	}
//	cfg, err := jobcenter.ConfigFromMap(file.JobCenter)
//
// 键名和 Spring Boot Starter 的配置项一致，大小写、连字符、下划线随便写（instance-name、instance_name、
// instanceName 是同一项）：
//
//	server、app、token   必填（enabled: false 时可以不写）
//	address              监听地址，默认 :9700。也可以和 Spring Boot Starter 一样分开写成 port 和 bind
//	advertise            报给中心的地址，默认按监听地址推断
//	instance-name        实例名，默认主机名
//	version              程序版本，只用来显示
//	shutdown-timeout     退出时最多等正在跑的任务多久，默认 10s；写成 500ms、1m30s、2h，只写数字按秒算
//	enabled              默认 true。写 false 时不启动执行器：不连中心、不监听端口，登记的任务不生效；
//	                     包级的 Run、Start、Attach 照样等到程序退出再返回。本地开发、测试时用
//
// 下面四项是这个程序在调度中心那边的设置，随心跳报给中心（在中心的页面上也看得到）。
// 同一个程序的几个实例要写成一样的值：中心按最后收到的那次心跳算。
//
//	auto-create          上报的任务里，中心还没有档案的自动建档。默认 false：在页面上逐个点「创建」
//	timezone             这个程序的定时表达式按哪个时区算，如 Asia/Shanghai。默认 UTC
//	retention-days       中心给这个程序的执行记录和日志留多少天，默认 30；写 -1 一直留着
//	log-level            任务执行时的日志报哪些级别到中心：debug、info、warn、error。默认 info。
//	                     也可以分一层写：log: { level: debug }
//
// 同一项的环境变量（JOB_CENTER_SERVER 这些）设了的话优先于配置文件。
// 有不认识的键、值的类型不对、必填项没写时返回错误，并点名是哪一项；值的取值合不合法由 New 检查。
func ConfigFromMap(m map[string]any) (Config, error) {
	if len(m) == 0 {
		return Config{}, errors.New("job-center 的配置段里什么都没有：至少要有 server、app、token 三项")
	}
	// 设了的环境变量优先：先从环境变量读，再用配置文件补上没设的项
	cfg := ConfigFromEnv()

	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	// 顺序固定下来：写错的不止一项时，每次报的是同一项
	sort.Slice(keys, func(i, j int) bool { return canonical(keys[i]) < canonical(keys[j]) })

	var (
		port                         int64
		bind                         string
		hasAddress, hasPort, hasBind bool
		disabled                     bool
	)
	// log-level 的值：字符串，小写之后是认识的级别之一，或者留空
	level := func(v any) (string, error) {
		s, ok := v.(string)
		if !ok {
			return "", errors.New("应该是字符串")
		}
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" && !validLogLevel(s) {
			return "", errors.New("应该是 debug、info、warn、error 之一")
		}
		return s, nil
	}
	for _, key := range keys {
		value := m[key]
		bad := func(reason string) error {
			return fmt.Errorf("job-center 配置里的 %s %s", key, reason)
		}
		text := func() (string, error) {
			s, ok := value.(string)
			if !ok {
				return "", bad("应该是字符串（值里有数字、冒号或者 # 时，用引号包起来）")
			}
			return strings.TrimSpace(s), nil
		}
		switch canonical(key) {
		case keyServer:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			if !envWins(EnvServer) {
				cfg.Center = s
			}
		case keyApp:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			if !envWins(EnvApp) {
				cfg.App = s
			}
		case keyToken:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			if !envWins(EnvToken) {
				cfg.Token = s
			}
		case keyAddress:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			if !envWins(EnvAddress) {
				cfg.Address = s
			}
			hasAddress = true
		case keyPort:
			n, ok := wholeNumber(value)
			if !ok || n < 0 || n > 65535 {
				return Config{}, bad("应该是 0–65535 的端口号（0 表示随便挑一个空闲的）")
			}
			port, hasPort = n, true
		case keyBind:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			bind, hasBind = s, true
		case keyAdvertise:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			if !envWins(EnvAdvertise) {
				cfg.Advertise = s
			}
		case keyName:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			if !envWins(EnvName) {
				cfg.Name = s
			}
		case keyVersion, keyAppVersion:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			if !envWins(EnvVersion) {
				cfg.Version = s
			}
		case keyTimeout:
			d, err := timeout(value)
			if err != nil {
				return Config{}, bad(err.Error())
			}
			cfg.ShutdownTimeout = d
		case keyEnabled:
			b, err := boolean(value)
			if err != nil {
				return Config{}, bad(err.Error())
			}
			disabled = !b
		case keyAutoCreate:
			b, err := boolean(value)
			if err != nil {
				return Config{}, bad(err.Error())
			}
			if !envWins(EnvAutoCreate) {
				cfg.AutoCreate = b
			}
		case keyTimezone:
			s, err := text()
			if err != nil {
				return Config{}, err
			}
			if !envWins(EnvTimezone) {
				cfg.Timezone = s
			}
		case keyRetention:
			// 留空、写 0 都是没写：用默认的 30 天
			if s, isText := value.(string); value != nil && (!isText || strings.TrimSpace(s) != "") {
				n, ok := wholeNumber(value)
				if !ok || n < -1 || n > 3650 {
					return Config{}, bad("应该是 1–3650 的天数（-1 表示一直留着；不写默认 30 天）")
				}
				if !envWins(EnvRetentionDays) {
					cfg.RetentionDays = int(n)
				}
			}
		case keyLogLevel:
			s, err := level(value)
			if err != nil {
				return Config{}, bad(err.Error())
			}
			if !envWins(EnvLogLevel) {
				cfg.LogLevel = s
			}
		case keyLog:
			// 分一层写：log: { level: debug }
			table, ok := value.(map[string]any)
			if !ok {
				return Config{}, bad("应该是一层，里面写 level（如 log: { level: debug }）；也可以直接写 log-level")
			}
			for k, v := range table {
				if canonical(k) != "level" {
					return Config{}, fmt.Errorf("job-center 配置里的 log.%s 不认识，只认 log.level", k)
				}
				s, err := level(v)
				if err != nil {
					return Config{}, fmt.Errorf("job-center 配置里的 log.level %s", err.Error())
				}
				if !envWins(EnvLogLevel) {
					cfg.LogLevel = s
				}
			}
		default:
			return Config{}, fmt.Errorf("job-center 配置里的 %s 不认识，可用的项：%s", key, strings.Join(configKeys, "、"))
		}
	}

	if hasAddress && (hasPort || hasBind) {
		return Config{}, errors.New("job-center 配置里 address 和 port、bind 只能写一种：address 是完整的监听地址（如 \":9700\"），port 和 bind 是分开写的端口和网卡")
	}
	if hasPort || hasBind {
		if !hasPort {
			port = defaultPort
		}
		if !envWins(EnvAddress) {
			cfg.Address = net.JoinHostPort(bind, strconv.FormatInt(port, 10))
		}
	}

	// 执行器被关掉了，用不着连中心：server、app、token 可以不写，别的项也不必再看
	if disabled {
		return Config{Disabled: true}, nil
	}

	var missing []string
	for _, item := range []struct {
		key, value string
	}{
		{keyServer, cfg.Center},
		{keyApp, cfg.App},
		{keyToken, cfg.Token},
	} {
		if strings.TrimSpace(item.value) == "" {
			missing = append(missing, item.key)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("job-center 配置里还缺：%s", strings.Join(missing, "、"))
	}
	return cfg, nil
}

// envWins 说明 name 这个环境变量设了没有：设了（而且不是空白）就用环境变量的值。
func envWins(name string) bool {
	return strings.TrimSpace(os.Getenv(name)) != ""
}

// boolean 读配置里的一个开关：bool，或者写成字符串的 true、false。
func boolean(value any) (bool, error) {
	if b, ok := value.(bool); ok {
		return b, nil
	}
	if s, ok := value.(string); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
			return b, nil
		}
	}
	return false, errors.New("应该是 true 或者 false")
}

// canonical 把键名变成规范形式：小写，去掉连字符、下划线和空格。
func canonical(key string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(key))
}

// wholeNumber 把配置里的一个整数取出来，不管配置库把它解析成哪种类型：
// YAML 库多半给 int，TOML 库给 int64，JSON 给 float64，viper 这类可能给 string。
func wholeNumber(value any) (int64, bool) {
	if s, ok := value.(string); ok {
		n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return n, err == nil
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if n := v.Uint(); n <= math.MaxInt64 {
			return int64(n), true
		}
	case reflect.Float32, reflect.Float64:
		if f := v.Float(); f == math.Trunc(f) && f >= math.MinInt64 && f < math.MaxInt64 {
			return int64(f), true
		}
	}
	return 0, false
}

// timeout 解析 shutdown-timeout：数字（或者只写了数字的字符串）按秒算，其余按时长解析；
// 留空（值是 nil 或者空串）就是没写。
func timeout(value any) (time.Duration, error) {
	if value == nil {
		return 0, nil
	}
	if n, ok := wholeNumber(value); ok {
		return time.Duration(n) * time.Second, nil
	}
	s, ok := value.(string)
	if !ok {
		return 0, errors.New("应该是时长，写成 500ms、1m30s、2h；只写数字按秒算")
	}
	d, err := duration(strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	if d < 0 {
		return 0, errors.New("不能是负数")
	}
	return d, nil
}

var daysPattern = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*d$`)

// duration 解析写成字符串的时长：time.ParseDuration 认的写法（500ms、1m30s、2h），再加上 7d 这样按天的。
func duration(text string) (time.Duration, error) {
	if text == "" {
		return 0, nil
	}
	bad := fmt.Errorf("取值非法: %q（写成 500ms、30s、10m、2h、7d 这样）", text)
	if m := daysPattern.FindStringSubmatch(text); m != nil {
		d, err := strconv.ParseFloat(m[1], 64)
		if err != nil || d < 0 {
			return 0, bad
		}
		return time.Duration(d * 24 * float64(time.Hour)), nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, bad
	}
	return d, nil
}
