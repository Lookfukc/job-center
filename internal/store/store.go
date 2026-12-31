// Package store 负责打开数据库、建表与升级，以及带过期时间的锁。
//
// 数据库中的时间统一为 Unix 毫秒数（见 model.Time）；同一套表结构可直接用于 SQLite、MySQL 和 PostgreSQL。
package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/Lookfukc/job-center/internal/config"
)

// Open 按配置中的数据库地址打开数据库并初始化连接池。仅建立连接和设置连接池，不建表。
func Open(cfg *config.Config, log *slog.Logger) (*gorm.DB, error) {
	database, err := cfg.DB()
	if err != nil {
		return nil, err
	}
	var dialector gorm.Dialector
	switch database.Driver {
	case config.DriverSQLite:
		// 数据库文件所在目录不存在时创建
		if err := os.MkdirAll(filepath.Dir(database.DSN), 0o755); err != nil {
			return nil, fmt.Errorf("创建目录 %s 失败: %w", filepath.Dir(database.DSN), err)
		}
		dialector = sqlite.Open(SQLiteDSN(database.DSN))
	case config.DriverMySQL:
		dialector = mysql.Open(database.DSN)
	case config.DriverPostgres:
		dialector = postgres.Open(database.DSN)
	default:
		return nil, fmt.Errorf("不支持的数据库 %q", database.Driver)
	}
	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:         sqlLogger{log},
		TranslateError: true,
		NowFunc:        func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	if database.Driver == config.DriverSQLite {
		// SQLite 同一时刻仅一个连接可写：所需连接数较少。写入被阻塞时驱动在锁上等待（busy_timeout），不立即报错。
		pool.SetMaxOpenConns(4)
		pool.SetMaxIdleConns(4)
	} else {
		pool.SetMaxOpenConns(16)
		pool.SetMaxIdleConns(8)
		// MySQL 会关闭长期闲置的连接：定期重建连接。
		pool.SetConnMaxLifetime(30 * time.Minute)
	}
	return db, nil
}

// SQLiteDSN 返回打开 path 所指 SQLite 文件的连接串：等锁最长 5 秒，WAL 日志模式，启用外键，
// 事务开始即获取写锁（两个事务同时先读后写时不会相互阻塞，而是排队等待）。
func SQLiteDSN(path string) string {
	u := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(path)}
	return u.String() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(1)&_txlock=immediate"
}

// Close 关闭数据库。
func Close(db *gorm.DB) error {
	pool, err := db.DB()
	if err != nil {
		return err
	}
	return pool.Close()
}

// sqlLogger 将 gorm 的日志接入进程的日志器：执行失败的 SQL 记为 error，耗时超过 200 毫秒的记为 warn，其余不记录。
type sqlLogger struct {
	log *slog.Logger
}

func (l sqlLogger) LogMode(gormlogger.LogLevel) gormlogger.Interface { return l }

func (l sqlLogger) Info(_ context.Context, msg string, args ...any) {
	l.log.Info(sqlMessage(msg, args))
}
func (l sqlLogger) Warn(_ context.Context, msg string, args ...any) {
	l.log.Warn(sqlMessage(msg, args))
}
func (l sqlLogger) Error(_ context.Context, msg string, args ...any) {
	l.log.Error(sqlMessage(msg, args))
}

func (l sqlLogger) Trace(_ context.Context, begin time.Time, fc func() (string, int64), err error) {
	// 未查询到记录属于正常结果，不视为错误。
	if err != nil && !errors.Is(err, gormlogger.ErrRecordNotFound) && !errors.Is(err, gorm.ErrDuplicatedKey) {
		sql, _ := fc()
		l.log.Error("SQL 执行失败", "sql", sql, "elapsed", time.Since(begin).Round(time.Millisecond).String(), "err", err)
		return
	}
	if elapsed := time.Since(begin); elapsed > 200*time.Millisecond {
		sql, _ := fc()
		l.log.Warn("SQL 执行较慢", "sql", sql, "elapsed", elapsed.Round(time.Millisecond).String())
	}
}

// sqlMessage 将 gorm 传入的「键, 值, 键, 值」拼接为可读的一行。
func sqlMessage(msg string, args ...any) string {
	if len(args) == 0 {
		return msg
	}
	out := msg
	for i := 0; i+1 < len(args); i += 2 {
		out += fmt.Sprintf(" %v=%v", args[i], args[i+1])
	}
	return out
}
