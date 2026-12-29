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

// Database 是解析好的数据库地址。
type Database struct {
	Driver string // sqlite、mysql 或 postgres
	DSN    string // 交给驱动的连接串。SQLite 时是数据库文件的绝对路径
}

// ParseDatabase 解析配置里的 database：开头的类型名决定用哪一种数据库，后面是地址。
//
//	sqlite:///data/job-center.db                                   数据库文件，也可以写相对路径：sqlite://data/job-center.db
//	mysql://user:password@db-host:3306/job_center?charset=utf8mb4  库名后面可以带驱动的参数
//	postgres://job_center:secret@db-host:5432/job_center?sslmode=disable
//
// 报错信息里不带回密码。
func ParseDatabase(raw string) (Database, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Database{}, errors.New("database 是空的：数据库地址写成 sqlite:///…、mysql://… 或 postgres://…，写进配置文件，或者用环境变量 " + EnvPrefix + "DATABASE 给")
	}
	kind, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return Database{}, fmt.Errorf("database 取值非法: %s（开头写 sqlite://、mysql:// 或 postgres://）", mask(raw))
	}
	switch strings.ToLower(kind) {
	case DriverSQLite:
		return sqliteFile(rest)
	case DriverMySQL:
		return mysqlDSN(rest)
	case "postgres", "postgresql":
		// PostgreSQL 驱动自己认这种地址，原样交给它
		return Database{Driver: DriverPostgres, DSN: raw}, nil
	}
	return Database{}, fmt.Errorf("database 的类型不认识: %q（可选 sqlite、mysql、postgres）", kind)
}

// DriverName 返回数据库地址开头的类型名（sqlite、mysql 或 postgres）；认不出来返回空串。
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

// SQLiteURL 拼出指向 file 这个 SQLite 文件的数据库地址。
func SQLiteURL(file string) string {
	return "sqlite://" + filepath.ToSlash(file)
}

// DB 解析配置里的数据库地址。
func (c *Config) DB() (Database, error) {
	return ParseDatabase(c.Database)
}

// sqliteFile 取出 SQLite 数据库文件的绝对路径。相对路径按启动时所在的目录算。
func sqliteFile(rest string) (Database, error) {
	if strings.Contains(rest, "?") {
		return Database{}, errors.New("database 用 SQLite 时只写数据库文件的路径，不要带 ? 参数")
	}
	path := rest
	// sqlite:///C:/data/job-center.db 是 Windows 盘符路径的写法，开头的斜杠不属于路径
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	if strings.TrimSpace(path) == "" {
		return Database{}, errors.New("database 用 SQLite 时要写数据库文件的路径，比如 sqlite:///data/job-center.db")
	}
	abs, err := filepath.Abs(filepath.FromSlash(path))
	if err != nil {
		return Database{}, fmt.Errorf("database 取值非法: %q", rest)
	}
	return Database{Driver: DriverSQLite, DSN: abs}, nil
}

// mysqlDSN 把 mysql://用户:密码@主机:3306/库名?参数 换成驱动要的 用户:密码@tcp(主机:3306)/库名?参数。
// 用户和密码按字面取：密码里有 @ : / 不用转义（@ 取最后一个）。
func mysqlDSN(rest string) (Database, error) {
	const form = "写成 mysql://用户:密码@主机:3306/库名"
	if strings.Contains(rest, "@tcp(") || strings.Contains(rest, "@unix(") {
		return Database{}, errors.New("database 用 MySQL 时不要写 tcp(…) 这种连接串，" + form)
	}
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return Database{}, errors.New("database 用 MySQL 时要写用户和主机，" + form)
	}
	user, password, _ := strings.Cut(rest[:at], ":")
	if user == "" {
		return Database{}, errors.New("database 用 MySQL 时要写用户名，" + form)
	}
	host, name, ok := strings.Cut(rest[at+1:], "/")
	if !ok || host == "" {
		return Database{}, errors.New("database 用 MySQL 时要写主机，" + form)
	}
	if name == "" {
		return Database{}, errors.New("database 用 MySQL 时要写库名，" + form)
	}
	auth := user
	if password != "" {
		auth = user + ":" + password
	}
	// clientFoundRows：让驱动把「条件匹配到的行数」当作影响到的行数报上来，PostgreSQL 和 SQLite 本来就是这样。
	// 中心好几处靠它判断「这一行改到了没有」（同一次到点只登记一遍、执行器心跳先改后建）；
	// MySQL 默认只数值变了的行，值没变的行匹配到了也报 0，会被误判成没改到。
	sep := "?"
	if strings.Contains(name, "?") {
		sep = "&"
	}
	return Database{Driver: DriverMySQL, DSN: auth + "@tcp(" + host + ")/" + name + sep + "clientFoundRows=true"}, nil
}

// mask 把地址里 @ 前面的密码换成 ***，报错时可以放心带上地址。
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
