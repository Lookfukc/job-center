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

// 配置文件中 job-center 配置段的键名（规范形式，与 canonical 的结果一致），与 Spring Boot Starter 的配置项同名；
// 不区分大小写、连字符、下划线，见 ConfigFromMap。
const (
	keyServer     = "server"
	keyApp        = "app"
	keyToken      = "token"
	keyAddress    = "address"
	keyPort       = "port"
	keyBind       = "bind"
	keyAdvertise  = "advertise"
	keyName       = "instancename" // 配置中写作 instance-name
	keyVersion    = "version"
	keyAppVersion = "appversion"      // 配置中写作 app-version
	keyTimeout    = "shutdowntimeout" // 配置中写作 shutdown-timeout
	keyEnabled    = "enabled"

	keyAutoCreate    = "autocreate" // 配置中写作 auto-create
	keyTimezone      = "timezone"
	keyRetention     = "retentiondays" // 配置中写作 retention-days
	keyLogLevel      = "loglevel"      // 配置中写作 log-level
	keyMaxReportSize = "maxreportsize" // 配置中写作 max-report-size
	keyMaxReportUnit = "maxreportunit" // 配置中写作 max-report-unit
	keyLog           = "log"           // 嵌套一层写法：log: { level: debug }
)

// configKeys 是配置段支持的全部键（文档中的写法），报错时列出。
var configKeys = []string{
	"server", "app", "token", "address", "port", "bind", "advertise", "instance-name", "version", "shutdown-timeout", "enabled",
	"auto-create", "timezone", "retention-days", "log-level", "max-report-size", "max-report-unit",
}

// defaultPort 是配置中只写了 bind 而未写 port 时使用的端口，与完全不写监听地址时相同。
const defaultPort = 9700

// ConfigFromMap 用程序配置文件中 job-center 配置段填充 Config，未写的项留空（由 New 填充默认值）。
//
// m 是程序自身的配置库解析后的配置段，格式不限，只需解析为「键 → 值」的表：
//
//	# config.yaml                       # config.toml
//	job-center:                         [job-center]
//	  server: http://job-center:8080     server = "http://job-center:8080"
//	  app: orders                        app    = "orders"
//	  token: 执行器令牌                   token  = "执行器令牌"
//
//	var file struct {
//		JobCenter map[string]any `yaml:"job-center"` // TOML 的 tag 是 `toml:"job-center"`
//	}
//	if err := yaml.Unmarshal(data, &file); err != nil {
//		log.Fatal(err)
//	}
//	cfg, err := jobcenter.ConfigFromMap(file.JobCenter)
//
// 键名与 Spring Boot Starter 的配置项一致，不区分大小写、连字符、下划线（instance-name、instance_name、
// instanceName 视为同一项）：
//
//	server、app、token   必填（enabled: false 时可省略）
//	address              监听地址，默认 :9700；也可按 Spring Boot Starter 的方式分开写为 port 和 bind
//	advertise            上报给中心的地址，默认按监听地址推断
//	instance-name        实例名，默认为主机名
//	version              程序版本，仅用于显示
//	shutdown-timeout     退出时等待运行中任务的最长时间，默认 10s；可写 500ms、1m30s、2h，纯数字按秒计
//	enabled              默认 true；为 false 时不启动执行器：不连接中心、不监听端口，注册的任务不生效；
//	                     包级 Run、Start、Attach 仍等待至程序退出后返回，适用于本地开发和测试
//
// 以下三项是程序在调度中心侧的设置，随心跳上报给中心（可在控制台查看）。
// 同一程序的各实例必须配置为相同的值：中心以最后收到的一次心跳为准。
//
//	auto-create          执行器上报的任务在中心尚不存在时自动注册；默认 false：须在控制台逐个创建
//	timezone             程序的定时表达式所用的时区，如 Asia/Shanghai；默认 UTC
//	retention-days       中心保留该程序执行记录和日志的天数，默认 30；-1 表示永久保留
//
// 以下三项只在本程序内生效，不上报给中心：
//
//	log-level            任务日志发送到中心的最低级别：debug、info、warn、error，默认 info；
//	                     也可嵌套一层写为 log: { level: debug }
//	max-report-size      单次推送日志、上报结果的请求体上限的数值，日志特别多时按这个大小分批推送，默认 1；
//	                     与单位的乘积须在 65536–16777216（64KB–16MB）之间，16 MB 是中心的上限
//	max-report-unit      max-report-size 的单位：KB 或 MB，不区分大小写，默认 MB
//
// 同一项的环境变量（JOB_CENTER_SERVER 等）已设置时优先于配置文件。
// 存在不支持的键、值的类型错误或必填项缺失时返回错误并指出具体项；取值是否合法由 New 检查。
func ConfigFromMap(m map[string]any) (Config, error) {
	if len(m) == 0 {
		return Config{}, errors.New("job-center 配置段为空：至少包含 server、app、token 三项")
	}
	// 已设置的环境变量优先：先读取环境变量，再用配置文件补充未设置的项
	cfg := ConfigFromEnv()

	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	// 固定遍历顺序：多项配置错误时，每次报出的是同一项
	sort.Slice(keys, func(i, j int) bool { return canonical(keys[i]) < canonical(keys[j]) })

	var (
		port                         int64
		bind                         string
		hasAddress, hasPort, hasBind bool
		disabled                     bool
	)
	// log-level 的值：字符串，转为小写后须为受支持的级别之一，或为空
	level := func(v any) (string, error) {
		s, ok := v.(string)
		if !ok {
			return "", errors.New("类型错误：应为字符串")
		}
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" && !validLogLevel(s) {
			return "", errors.New("取值非法：应为 debug、info、warn、error 之一")
		}
		return s, nil
	}
	for _, key := range keys {
		value := m[key]
		bad := func(reason string) error {
			return fmt.Errorf("job-center 配置项 %s %s", key, reason)
		}
		text := func() (string, error) {
			s, ok := value.(string)
			if !ok {
				return "", bad("类型错误：应为字符串（值包含数字、冒号或 # 时需加引号）")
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
				return Config{}, bad("取值非法：应为 0–65535 的端口号（0 表示由系统分配空闲端口）")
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
			// 留空或写 0 均视为未设置：使用默认的 30 天
			if s, isText := value.(string); value != nil && (!isText || strings.TrimSpace(s) != "") {
				n, ok := wholeNumber(value)
				if !ok || n < -1 || n > 3650 {
					return Config{}, bad("取值非法：应为 1–3650 的天数（-1 表示永久保留；未设置时默认 30 天）")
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
		case keyMaxReportSize:
			// 留空或写 0 均视为未设置：使用默认的 1 MB
			if s, isText := value.(string); value != nil && (!isText || strings.TrimSpace(s) != "") {
				n, ok := wholeNumber(value)
				if !ok || n < math.MinInt32 || n > math.MaxInt32 {
					return Config{}, badReportNumber("job-center 配置项 "+key, quoted(value))
				}
				if !envWins(EnvMaxReportSize) {
					cfg.MaxReportSize, cfg.maxReportSizeName = int(n), "job-center 配置项 "+key
				}
			}
		case keyMaxReportUnit:
			// 留空视为未设置：使用默认的 MB；是否为 KB、MB 由 New 检查
			s := ""
			if value != nil {
				var err error
				if s, err = text(); err != nil {
					return Config{}, err
				}
			}
			if !envWins(EnvMaxReportUnit) && s != "" {
				cfg.MaxReportUnit, cfg.maxReportUnitName = s, "job-center 配置项 "+key
			}
		case keyLog:
			// 嵌套一层写法：log: { level: debug }
			table, ok := value.(map[string]any)
			if !ok {
				return Config{}, bad("格式错误：应为包含 level 的表（如 log: { level: debug }），也可直接写 log-level")
			}
			for k, v := range table {
				if canonical(k) != "level" {
					return Config{}, fmt.Errorf("job-center 配置项 log.%s 不支持：仅支持 log.level", k)
				}
				s, err := level(v)
				if err != nil {
					return Config{}, fmt.Errorf("job-center 配置项 log.level %s", err.Error())
				}
				if !envWins(EnvLogLevel) {
					cfg.LogLevel = s
				}
			}
		default:
			return Config{}, fmt.Errorf("job-center 配置项 %s 不支持，可用配置项：%s", key, strings.Join(configKeys, "、"))
		}
	}

	if hasAddress && (hasPort || hasBind) {
		return Config{}, errors.New("job-center 配置项 address 与 port、bind 只能使用一种：address 为完整的监听地址（如 \":9700\"），port 和 bind 为分开指定的端口和网卡")
	}
	if hasPort || hasBind {
		if !hasPort {
			port = defaultPort
		}
		if !envWins(EnvAddress) {
			cfg.Address = net.JoinHostPort(bind, strconv.FormatInt(port, 10))
		}
	}

	// 请求体上限：配置文件中写入的数值与单位在此先行检查（未写的按默认值），报错时指出配置项，无需等到启动。
	// 数值或单位已由环境变量设置时，环境变量中的值此时尚未解析，配置文件中的两项一律留待 New 按最终生效的值检查。
	if !envWins(EnvMaxReportSize) && !envWins(EnvMaxReportUnit) && (cfg.maxReportSizeName != "" || cfg.maxReportUnitName != "") {
		// 只写了一项时，另一项按文档中的名称报出
		sizeName, unitName := cfg.maxReportSizeName, cfg.maxReportUnitName
		if sizeName == "" {
			sizeName = "job-center 配置项 max-report-size"
		}
		if unitName == "" {
			unitName = "job-center 配置项 max-report-unit"
		}
		if _, err := checkReportLimit(sizeName, unitName, cfg.MaxReportSize, cfg.MaxReportUnit); err != nil {
			return Config{}, err
		}
	}

	// 执行器已关闭，无需连接中心：server、app、token 可省略，其余项不再检查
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
		return Config{}, fmt.Errorf("job-center 配置缺少必填项：%s", strings.Join(missing, "、"))
	}
	return cfg, nil
}

// envWins 判断环境变量 name 是否已设置（非空白）；已设置时使用环境变量的值。
func envWins(name string) bool {
	return strings.TrimSpace(os.Getenv(name)) != ""
}

// boolean 读取配置中的一个开关：类型为 bool，或为字符串形式的 true、false。
func boolean(value any) (bool, error) {
	if b, ok := value.(bool); ok {
		return b, nil
	}
	if s, ok := value.(string); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
			return b, nil
		}
	}
	return false, errors.New("取值非法：应为 true 或 false")
}

// canonical 将键名转换为规范形式：转为小写，去掉连字符、下划线和空格。
func canonical(key string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(key))
}

// quoted 写出配置中的一个值，报错时使用：字符串加引号，其余按原样。
func quoted(value any) string {
	if s, ok := value.(string); ok {
		return strconv.Quote(s)
	}
	return fmt.Sprint(value)
}

// reportLimit 是校验后的请求体上限：生效的数值、单位与换算出的字节数。
type reportLimit struct {
	size  int
	unit  string
	bytes int64
}

// checkReportLimit 校验请求体上限并返回生效的数值、单位与字节数。单位不区分大小写，为空表示未设置，使用默认的 MB；
// 数值为 0 表示未设置，使用默认值 1，单位照常生效；数值与单位相乘的结果须在 MinReportBytes–MaxReportBytes 之间。
// 报错时以 sizeItem、unitItem 称呼数值与单位（配置项、环境变量名或 Config 字段名）。
func checkReportLimit(sizeItem, unitItem string, size int, unit string) (reportLimit, error) {
	text := strings.TrimSpace(unit)
	unit = strings.ToUpper(text)
	if unit == "" {
		unit = DefaultMaxReportUnit
	}
	factor, ok := reportUnitFactor(unit)
	if !ok {
		return reportLimit{}, fmt.Errorf("%s 取值非法：%q（应为 KB 或 MB）", unitItem, text)
	}
	if size < 0 {
		return reportLimit{}, fmt.Errorf("%s 取值非法：%d，应为非负整数", sizeItem, size)
	}
	if size == 0 {
		size = DefaultMaxReportSize
	}
	// 乘积超出 int64 时按上限返回，由取值范围检查报错
	bytes := int64(size)
	if bytes > math.MaxInt64/factor {
		bytes = math.MaxInt64
	} else {
		bytes *= factor
	}
	if bytes < MinReportBytes || bytes > MaxReportBytes {
		return reportLimit{}, fmt.Errorf("%s 取值非法：%d %s（%d 字节），应在 %d–%d 之间（64KB–16MB）",
			sizeItem, size, unit, bytes, MinReportBytes, MaxReportBytes)
	}
	return reportLimit{size: size, unit: unit, bytes: bytes}, nil
}

// reportUnitFactor 返回单位 unit 对应的字节数；unit 须为大写的 KB 或 MB，其余单位返回 false。
func reportUnitFactor(unit string) (int64, bool) {
	switch unit {
	case UnitKB:
		return 1024, true
	case UnitMB:
		return 1024 * 1024, true
	}
	return 0, false
}

// badReportNumber 报告请求体上限的数值不是整数：item 为配置项或环境变量名，shown 为该值在报错中的写法。
func badReportNumber(item, shown string) error {
	return fmt.Errorf("%s 取值非法：%s（应为非负整数，与单位相乘后须在 %d–%d 字节之间）", item, shown, MinReportBytes, MaxReportBytes)
}

// wholeNumber 读取配置中的一个整数，不依赖配置库解析出的具体类型：
// YAML 库通常为 int，TOML 库为 int64，JSON 为 float64，viper 等库可能为 string。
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

// timeout 解析 shutdown-timeout：数字（或纯数字字符串）按秒计，其余按时长格式解析；
// 留空（值为 nil 或空串）视为未设置。
func timeout(value any) (time.Duration, error) {
	if value == nil {
		return 0, nil
	}
	if n, ok := wholeNumber(value); ok {
		return time.Duration(n) * time.Second, nil
	}
	s, ok := value.(string)
	if !ok {
		return 0, errors.New("类型错误：应为时长（如 500ms、1m30s、2h；纯数字按秒计）")
	}
	d, err := duration(strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	if d < 0 {
		return 0, errors.New("取值非法：不能为负数")
	}
	return d, nil
}

var daysPattern = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*d$`)

// duration 解析字符串形式的时长：time.ParseDuration 支持的格式（500ms、1m30s、2h），以及 7d 等按天的格式。
func duration(text string) (time.Duration, error) {
	if text == "" {
		return 0, nil
	}
	bad := fmt.Errorf("取值非法：%q（应为 500ms、30s、10m、2h、7d 等格式）", text)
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
