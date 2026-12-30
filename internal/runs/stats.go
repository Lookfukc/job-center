package runs

import (
	"context"
	"sort"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/model"
)

// 一次统计的上限：时间最长一年，执行最多一百万次。超了由接口回 400，让人把范围缩小。
const (
	MaxStatsSpan = 366 * 24 * time.Hour
	MaxStatsRuns = 1_000_000
	maxStatsJobs = 1000 // 每个任务的统计最多列这么多，次数多的在前
	statsBatch   = 2000
)

// JobStats 是一个任务在这段时间里的执行情况。
type JobStats struct {
	JobID   uint64 `json:"jobId"`
	App     string `json:"app"`
	Name    string `json:"name"`
	Total   int64  `json:"total"`
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
	Running int64  `json:"running"` // 还没结束的（待执行、执行中）
	AvgMs   int64  `json:"avgMs"`   // 平均耗时（毫秒），只算有开始和结束时刻的；一次都没有是 0
	MaxMs   int64  `json:"maxMs"`   // 最长耗时（毫秒）
}

// HourStats 是一个小时的执行次数。At 是这个小时开始的时刻。
type HourStats struct {
	At       model.Time       `json:"at"`
	ByStatus map[string]int64 `json:"byStatus"`
}

// Stats 是一段时间里的执行统计，按触发时刻算，重试的每次各算一次。
type Stats struct {
	Total    int64            `json:"total"`
	ByStatus map[string]int64 `json:"byStatus"`
	AvgMs    int64            `json:"avgMs"` // 平均耗时（毫秒），只算有开始和结束时刻的
	MaxMs    int64            `json:"maxMs"` // 最长耗时（毫秒）
	Timed    int64            `json:"timed"` // 算进耗时的执行次数
	Hours    []HourStats      `json:"hours"` // 每个小时一格，按时刻排好
	Jobs     []JobStats       `json:"jobs"`  // 每个任务一行，次数多的在前
}

// Count 数出 from（含）到 to（不含）之间触发的执行有多少次。apps 不是 nil 时只数这几个应用里的。
func (s *Service) Count(ctx context.Context, from, to time.Time, apps []string) (int64, error) {
	var n int64
	q := s.db.WithContext(ctx).Model(&model.JobRun{}).
		Where("triggered >= ? AND triggered < ?", model.FromTime(from), model.FromTime(to))
	if apps != nil {
		q = q.Where("app IN ?", apps)
	}
	err := q.Count(&n).Error
	return n, err
}

// Stats 统计 from（含）到 to（不含）之间触发的执行：总共多少次、各种状态多少次、每个小时多少次、每个任务多少次。
// apps 不是 nil 时只统计这几个应用里的。
//
// offset 是看报表的人所在时区相对 UTC 的偏移，小时按它归：偏移是东八区时，当地的 9 点到 10 点算一个小时。
// 记录是一条一条读出来在内存里累加的：三种数据库算时间的函数各不相同，这样写不用分方言。
func (s *Service) Stats(ctx context.Context, from, to time.Time, offset time.Duration, apps []string) (*Stats, error) {
	// 读的时候只取要用的这几列。id 得带上：分批读靠它记住读到哪儿了
	type row struct {
		ID        string
		Triggered model.Time
		Status    string
		JobID     uint64
		App       string
		JobName   string
		Started   model.Time
		Finished  model.Time
	}
	type job struct {
		st  JobStats
		sum int64 // 耗时的总和，用来算平均
		n   int64 // 算进耗时的次数
	}
	offsetMs := offset.Milliseconds()
	st := &Stats{ByStatus: map[string]int64{}, Hours: []HourStats{}, Jobs: []JobStats{}}
	hours := map[int64]map[string]int64{}
	jobs := map[uint64]*job{}
	var sum int64

	var rows []row
	query := s.db.WithContext(ctx).Model(&model.JobRun{}).
		Select("id", "triggered", "status", "job_id", "app", "job_name", "started", "finished").
		Where("triggered >= ? AND triggered < ?", model.FromTime(from), model.FromTime(to))
	if apps != nil {
		query = query.Where("app IN ?", apps)
	}
	err := query.FindInBatches(&rows, statsBatch, func(_ *gorm.DB, _ int) error {
		for i := range rows {
			r := &rows[i]
			st.Total++
			st.ByStatus[r.Status]++

			h := (r.Triggered.Millis() + offsetMs) / 3_600_000
			bucket := hours[h]
			if bucket == nil {
				bucket = map[string]int64{}
				hours[h] = bucket
			}
			bucket[r.Status]++

			j := jobs[r.JobID]
			if j == nil {
				j = &job{st: JobStats{JobID: r.JobID, App: r.App, Name: r.JobName}}
				jobs[r.JobID] = j
			}
			j.st.Total++
			switch r.Status {
			case model.RunSuccess:
				j.st.Success++
			case model.RunFailed:
				j.st.Failed++
			case model.RunQueued, model.RunRunning:
				j.st.Running++
			}

			if !r.Started.IsZero() && !r.Finished.IsZero() {
				ms := r.Finished.Sub(r.Started).Milliseconds()
				if ms < 0 {
					ms = 0
				}
				sum += ms
				st.Timed++
				if ms > st.MaxMs {
					st.MaxMs = ms
				}
				j.sum += ms
				j.n++
				if ms > j.st.MaxMs {
					j.st.MaxMs = ms
				}
			}
		}
		return nil
	}).Error
	if err != nil {
		return nil, err
	}

	if st.Timed > 0 {
		st.AvgMs = sum / st.Timed
	}
	for h, byStatus := range hours {
		// 这个小时在当地日历上的起点，换回真实的时刻
		st.Hours = append(st.Hours, HourStats{At: model.FromMillis(h*3_600_000 - offsetMs), ByStatus: byStatus})
	}
	sort.Slice(st.Hours, func(i, j int) bool { return st.Hours[i].At.Before(st.Hours[j].At) })
	for _, j := range jobs {
		if j.n > 0 {
			j.st.AvgMs = j.sum / j.n
		}
		st.Jobs = append(st.Jobs, j.st)
	}
	sort.Slice(st.Jobs, func(i, j int) bool {
		a, b := st.Jobs[i], st.Jobs[j]
		if a.Total != b.Total {
			return a.Total > b.Total
		}
		if a.App != b.App {
			return a.App < b.App
		}
		return a.Name < b.Name
	})
	if len(st.Jobs) > maxStatsJobs {
		st.Jobs = st.Jobs[:maxStatsJobs]
	}
	return st, nil
}
