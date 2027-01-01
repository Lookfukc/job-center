package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// 数据库地址开头的类型名。
const (
	DriverSQLite   = "sqlite"
	DriverMySQL    = "mysql"
	DriverPostgres = "postgres"
)

// Database 是解析后的数据库地址。
type Database struct {
	Driver string // sqlite、mysql 或 postgres
	DSN    string // 传给驱动的连接串。SQLite 时为数据库文件的绝对路径。
}

// ParseDatabase 解析配置中的 database：开头的类型名决定数据库类型，其后为地址。
//
//	sqlite:///data/job-center.db                                   数据库文件，也可使用相对路径：sqlite://data/job-center.db
//	mysql://user:password@db-host:3306/job_center?charset=utf8mb4  库名后可附带驱动参数
//	postgres://job_center:secret@db-host:5432/job_center?sslmode=disable
//
// 报错信息中不包含密码。
func ParseDatabase(raw string) (Database, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Database{}, errors.New("database 为空：数据库地址应写成 sqlite:///…、mysql://… 或 postgres://…，写入配置文件，或通过环境变量 " + EnvPrefix + "DATABASE 提供")
	}
	kind, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return Database{}, fmt.Errorf("database 取值非法: %s（须以 sqlite://、mysql:// 或 postgres:// 开头）", mask(raw))
	}
	switch strings.ToLower(kind) {
	case DriverSQLite:
		return sqliteFile(rest)
	case DriverMySQL:
		return mysqlDSN(rest)
	case "postgres", "postgresql":
		// PostgreSQL 驱动直接支持该格式，不作转换
		return Database{Driver: DriverPostgres, DSN: raw}, nil
	}
	return Database{}, fmt.Errorf("database 的类型无法识别: %q（可选 sqlite、mysql、postgres）", kind)
}

// DriverName 返回数据库地址开头的类型名（sqlite、mysql 或 postgres）；无法识别时返回空串。
func DriverName(database string) string {
	kind, _, ok := strings.Cut(strings.TrimSpace(database), "://")
	if !ok {
		return ""
	}
	switch kind = strings.ToLower(kind); kind {
	case DriverSQLite, DriverMySQL:
		return kind
	case "postgres", "postgresql":
		return DriverPostgres
	}
	return ""
}

// SQLiteURL 返回指向 file 所指 SQLite 文件的数据库地址。
func SQLiteURL(file string) string {
	return "sqlite://" + filepath.ToSlash(file)
}

// DB 解析配置中的数据库地址。
func (c *Config) DB() (Database, error) {
	return ParseDatabase(c.Database)
}

// sqliteFile 返回 SQLite 数据库文件的绝对路径。相对路径按启动时所在目录解析。
func sqliteFile(rest string) (Database, error) {
	if strings.Contains(rest, "?") {
		return Database{}, errors.New("database 使用 SQLite 时仅填写数据库文件路径，不可附带 ? 参数")
	}
	path := rest
	// sqlite:///C:/data/job-center.db 是 Windows 盘符路径的写法，开头的斜杠不属于路径
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	if strings.TrimSpace(path) == "" {
		return Database{}, errors.New("database 使用 SQLite 时须填写数据库文件路径，如 sqlite:///data/job-center.db")
	}
	abs, err := filepath.Abs(filepath.FromSlash(path))
	if err != nil {
		return Database{}, fmt.Errorf("database 取值非法: %q", rest)
	}
	return Database{Driver: DriverSQLite, DSN: abs}, nil
}

// mysqlDSN 将 mysql://用户:密码@主机:3306/库名?参数 转换为驱动所需的 用户:密码@tcp(主机:3306)/库名?参数。
// 用户和密码按字面取值：密码含 @ : / 时无需转义（@ 取最后一个）。
func mysqlDSN(rest string) (Database, error) {
	const form = "应写成 mysql://用户:密码@主机:3306/库名"
	if strings.Contains(rest, "@tcp(") || strings.Contains(rest, "@unix(") {
		return Database{}, errors.New("database 使用 MySQL 时不支持 tcp(…) 形式的连接串，" + form)
	}
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return Database{}, errors.New("database 使用 MySQL 时须填写用户和主机，" + form)
	}
	user, password, _ := strings.Cut(rest[:at], ":")
	if user == "" {
		return Database{}, errors.New("database 使用 MySQL 时须填写用户名，" + form)
	}
	host, name, ok := strings.Cut(rest[at+1:], "/")
	if !ok || host == "" {
		return Database{}, errors.New("database 使用 MySQL 时须填写主机，" + form)
	}
	if name == "" {
		return Database{}, errors.New("database 使用 MySQL 时须填写库名，" + form)
	}
	auth := user
	if password != "" {
		auth = user + ":" + password
	}
	// clientFoundRows：使驱动将「条件匹配到的行数」作为受影响行数返回，PostgreSQL 和 SQLite 默认如此。
	// 中心多处依赖它判断「该行是否更新成功」（同一次触发只创建一次执行记录、执行器心跳先更新后创建）；
	// MySQL 默认仅统计值发生变化的行，值未变化但匹配到的行也返回 0，会被误判为未更新。
	sep := "?"
	if strings.Contains(name, "?") {
		sep = "&"
	}
	return Database{Driver: DriverMySQL, DSN: auth + "@tcp(" + host + ")/" + name + sep + "clientFoundRows=true"}, nil
}

// mask 将地址中 @ 之前的密码替换为 ***，使报错信息可以安全地包含地址。
func mask(raw string) string {
	start := 0
	if i := strings.Index(raw, "://"); i >= 0 {
		start = i + 3
	}
	at := strings.LastIndex(raw, "@")
	if at < start {
		return raw
	}
	if colon := strings.Index(raw[start:at], ":"); colon >= 0 {
		return raw[:start+colon+1] + "***" + raw[at:]
	}
	return raw
}
