package runs

import (
	"context"
	"sort"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/model"
)

// 单次统计的上限：时间跨度最长一年，执行次数最多一百万。超出时接口返回 400，要求缩小范围。
const (
	MaxStatsSpan = 366 * 24 * time.Hour
	MaxStatsRuns = 1_000_000
	maxStatsJobs = 1000 // 按任务统计的最大条数，按次数降序
	statsBatch   = 2000
)

// JobStats 是一个任务在统计时段内的执行情况。
type JobStats struct {
	JobID   uint64 `json:"jobId"`
	App     string `json:"app"`
	Name    string `json:"name"`
	Total   int64  `json:"total"`
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
	Running int64  `json:"running"` // 尚未结束的（排队中、执行中）
	AvgMs   int64  `json:"avgMs"`   // 平均耗时（毫秒），仅统计有开始和结束时刻的执行；无数据时为 0
	MaxMs   int64  `json:"maxMs"`   // 最长耗时（毫秒）
}

// HourStats 是一个小时的执行次数。At 为该小时的起始时刻。
type HourStats struct {
	At       model.Time       `json:"at"`
	ByStatus map[string]int64 `json:"byStatus"`
}

// Stats 是一个时段内的执行统计，按触发时刻统计，每次重试各计一次。
type Stats struct {
	Total    int64            `json:"total"`
	ByStatus map[string]int64 `json:"byStatus"`
	AvgMs    int64            `json:"avgMs"` // 平均耗时（毫秒），仅统计有开始和结束时刻的执行
	MaxMs    int64            `json:"maxMs"` // 最长耗时（毫秒）
	Timed    int64            `json:"timed"` // 计入耗时的执行次数
	Hours    []HourStats      `json:"hours"` // 每小时一项，按时刻排序
	Jobs     []JobStats       `json:"jobs"`  // 每个任务一项，按次数降序
}

// Count 返回 from（含）到 to（不含）之间触发的执行次数。apps 不为 nil 时仅统计这些应用。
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

// Stats 统计 from（含）到 to（不含）之间触发的执行：总次数、各状态次数、每小时次数、每个任务的次数。
// apps 不为 nil 时仅统计这些应用。
//
// offset 是报表查看者所在时区相对 UTC 的偏移，按该偏移划分小时：偏移为东八区时，当地时间 9 点到 10 点计为一个小时。
// 记录逐条读出后在内存中累加：三种数据库的时间函数各不相同，该方式无需区分方言。
func (s *Service) Stats(ctx context.Context, from, to time.Time, offset time.Duration, apps []string) (*Stats, error) {
	// 只读取需要的列。须包含 id：分批读取依靠它记录读取位置。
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
		sum int64 // 耗时总和，用于计算平均值
		n   int64 // 计入耗时的次数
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
		// 该小时在当地时间日历上的起点，换算为实际时刻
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
