// Package store 负责打开数据库、建表升级，以及带过期时间的锁。
//
// 库里的时间一律是 Unix 毫秒数（见 model.Time），同一套表结构在 SQLite、MySQL、PostgreSQL 上都能直接用。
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

// Open 按配置里的数据库地址打开数据库，建好连接池。只连接和设连接池，不建表。
func Open(cfg *config.Config, log *slog.Logger) (*gorm.DB, error) {
	database, err := cfg.DB()
	if err != nil {
		return nil, err
	}
	var dialector gorm.Dialector
	switch database.Driver {
	case config.DriverSQLite:
		// 数据库文件所在的目录没有就建出来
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
		// SQLite 同一时刻只有一个连接能写：连接数不用多。写不进去时驱动会在锁上等（busy_timeout），不立刻报错。
		pool.SetMaxOpenConns(4)
		pool.SetMaxIdleConns(4)
	} else {
		pool.SetMaxOpenConns(16)
		pool.SetMaxIdleConns(8)
		// MySQL 会掐掉闲置太久的连接：定期换新的。
		pool.SetConnMaxLifetime(30 * time.Minute)
	}
	return db, nil
}

// SQLiteDSN 拼出打开 path 这个 SQLite 文件的连接串：等锁最多 5 秒，WAL 日志模式，开外键，
// 事务一开始就拿写锁（两个事务同时先读后写时不会互相卡死，而是排队等）。
func SQLiteDSN(path string) string {
	u := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(path)}
	return u.String() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(1)&_txlock=immediate"
}

// Close 关掉数据库。
func Close(db *gorm.DB) error {
	pool, err := db.DB()
	if err != nil {
		return err
	}
	return pool.Close()
}

// sqlLogger 把 gorm 的日志接到进程的日志器上：出错的 SQL 记成 error，超过 200 毫秒的记成 warn，其余不记。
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
	// 查不到那一行是正常结果，不算出错。
	if err != nil && !errors.Is(err, gormlogger.ErrRecordNotFound) && !errors.Is(err, gorm.ErrDuplicatedKey) {
		sql, _ := fc()
		l.log.Error("SQL 执行出错", "sql", sql, "elapsed", time.Since(begin).Round(time.Millisecond).String(), "err", err)
		return
	}
	if elapsed := time.Since(begin); elapsed > 200*time.Millisecond {
		sql, _ := fc()
		l.log.Warn("SQL 执行较慢", "sql", sql, "elapsed", elapsed.Round(time.Millisecond).String())
	}
}

// sqlMessage 把 gorm 传来的「键, 值, 键, 值」拼成可读的一行。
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
