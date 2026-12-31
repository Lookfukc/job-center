# Java Starter

添加一个依赖、配置三行，Spring Boot 程序中的方法即成为 job-center 调度中心的任务。

单个 jar，支持 JDK 11 及以上，兼容 Spring Boot 2.1 至 4.2，无需修改业务的任何依赖。

## 功能

- 启动时扫描标注 `@JobCenterJob` 的方法和 `JobDefinition` bean，注册到执行器，无需额外注册。
- 执行器使用独立端口（默认 9700）接收中心下发的执行、终止和状态查询请求；与业务程序的端口无关，不占用其线程，也不经过其拦截器和安全配置。
- 按中心规定的间隔上报心跳（默认 30 秒一次），携带任务清单。
- 收到中心的下发后执行任务：按任务的阻塞策略排队、丢弃、覆盖或合并；超时后自动取消并上报失败。
- 任务日志批量推送（每 2 秒或 64 行），结果上报给中心；上报失败时退避重试，最长重试 1 小时。
- 程序退出时等待运行中的任务结束（默认最多 10 秒），未结束的按失败上报给中心。

## 引入

```xml
<dependency>
    <groupId>io.github.lookfukc</groupId>
    <artifactId>job-center-spring-boot-starter</artifactId>
    <version>0.4.0</version>
</dependency>
```

## 配置

```yaml
job-center:
  server: http://job-center:8080   # 调度中心地址
  token: 至少 16 位的字符串          # 与中心的 executor_token 相同
  auto-create: true                 # 可选：代码中的任务上报后自动注册
  timezone: Asia/Shanghai           # 可选：任务使用的时区，未配置时为 UTC
```

未配置 `server` 时执行器不启动，仅在启动日志中输出一次警告。本地开发、运行单元测试时可采用此方式关闭。

| 配置 | 默认 | 说明 |
| --- | --- | --- |
| `job-center.enabled` | `true` | `false` 时不创建任何 bean，任务注解不生效 |
| `job-center.server` | 空 | 调度中心地址 |
| `job-center.app` | `spring.application.name` | 应用名。同一程序的多个实例使用相同的名称，中心按应用分组并分配执行 |
| `job-center.token` | 空 | 执行器令牌，至少 16 位 |
| `job-center.port` | `9700` | 执行器监听的端口，0–65535。`0` 表示自动选择空闲端口；1024 以下的端口在 Linux 上需要管理员权限才能监听。修改端口后，`job-center.advertise` 中的端口须同步修改 |
| `job-center.bind` | 空 | 仅监听指定网卡的 IP，未配置表示监听所有网卡 |
| `job-center.advertise` | 自动获取本机 IP 和端口 | 上报给中心的地址（`host:port`），须为中心可访问的地址。端口范围为 1–65535，不能为 `0` |
| `job-center.instance-name` | 主机名 | 实例名，仅用于显示 |
| `job-center.version` | 空 | 程序版本，仅用于显示 |
| `job-center.shutdown-timeout` | `10s` | 退出时等待运行中任务结束的最长时间。写法如 `500ms`、`1m30s`、`2h`，只写数字按秒计 |
| `job-center.auto-create` | `false` | 代码中存在、中心未注册的任务，上报时自动注册 |
| `job-center.timezone` | 空 | 应用的任务计算定时表达式使用的时区，如 `Asia/Shanghai`。空为 UTC |
| `job-center.retention-days` | `30` | 应用的执行记录和日志在中心的保留天数，1–3650；`-1` 表示永久保留 |
| `job-center.log-level` | `info` | 任务执行日志上报中心的最低级别：`debug`、`info`、`warn`、`error` |

最后四项为应用在调度中心中的设置，随心跳上报给中心，可在控制台的「执行器」下查看。
同一程序的多个实例须配置相同的值：中心以最后收到的心跳为准。

配置 `server` 后，其余配置不合法（令牌过短、端口越界、时长格式错误、时区名无法识别、保留天数越界）时，程序启动失败，日志中注明具体配置项。

## 定义任务：方法注解

```java
@Component
public class ReportJobs {

    @JobCenterJob(name = "report.daily", title = "日报", cron = "0 0 2 * * *", timeoutSec = 600)
    public String daily(JobContext ctx) throws Exception {
        ctx.logger().info("开始生成", "日期", LocalDate.now());
        String path = reportService.generate(ctx.param());
        return path;                       // 返回值即执行结果，在控制台中查看
    }
}
```

方法要求：

- 公共实例方法，返回 `void` 或 `String`，参数为空或一个 `JobContext`，可抛出受检异常。
- bean 被代理（如 `@Transactional`）时同样支持，调用经过代理，事务仍然生效。

注解选项：

| 选项 | 默认 | 说明 |
| --- | --- | --- |
| `name` | 必填 | 任务名，字母、数字、点、下划线、连字符，1–63 位 |
| `title` / `description` | 空 | 显示名、说明 |
| `cron` | 空 | 6 位定时表达式（带秒）。空表示仅支持手动执行 |
| `param` | 空 | 默认参数 |
| `timeoutSec` | `0` | 超时秒数，`0` 表示不限 |
| `blockStrategy` | `SERIAL` | 上一次执行尚未结束时再次触发的处理方式：`SERIAL` 排队、`DISCARD` 丢弃、`COVER` 终止上一次执行后执行本次、`MERGE` 合并（见下文） |
| `routeStrategy` | `FIRST` | 多个实例时的分配方式：`FIRST` 固定第一个、`ROUND` 轮询、`FAILOVER` 优先上次成功的实例、`SHARD` 分片广播（见下文） |
| `retryCount` | `0` | 失败后的重试次数，最多 10 |
| `retryIntervalSec` | `0` | 重试间隔秒数，最多 3600 |

任务重名时程序启动失败。

**`MERGE`（合并）**：最多保留一次等待中的触发。已有一次等待执行时，新的触发不另行排队，而是并入那一次，按最新一次计算（触发时间、参数、操作人均为最新一次触发）。适用于「执行一次即处理全部积压」的任务：连续触发三次，最终只多执行一次。

**`SHARD`（分片广播）**：每次触发时，上报了该任务的每个在线实例各执行一次，各携带一个分片号。每次执行在控制台中为一条普通的执行记录，分别记录日志和结果；某一片失败时只重试该片，片号不变。任务按分片号划分数据，每个实例只处理属于本片的数据：

```java
@JobCenterJob(name = "rebuild-index", title = "重建索引", routeStrategy = RouteStrategy.SHARD)
String rebuildIndex(JobContext ctx) throws Exception {
    int index = ctx.shardIndex(); // 分片序号，从 0 起
    int total = ctx.shardTotal(); // 本次分片总数
    ctx.logger().info("处理本实例的分片", "分片", index + "/" + total);

    int n = 0;
    for (int i = 0; i < ids.size(); i++) {
        if (i % total != index) {
            continue; // 其他实例的分片
        }
        ctx.throwIfCancelled();
        service.rebuild(ids.get(i));
        n++;
    }
    return "重建了 " + n + " 条";
}
```

实例上线、下线后，下一次触发按当时的实例数重新分片，因此 `shardTotal()` 在每次执行时可能不同，不应缓存。只有一个实例在线时，该实例分到唯一的一片（`0/1`）。

`cron` 可使用 `Crons` 中的常量：`Crons.HOURLY` 每小时整点、`Crons.DAILY` 每天 0 点、`Crons.WEEKLY` 每周一 0 点、`Crons.MONTHLY` 每月 1 号 0 点、`Crons.YEARLY` 每年 1 月 1 日 0 点，例如 `cron = Crons.DAILY`。自定义时刻使用 `Crons` 的方法：`Crons.every(10, TimeUnit.MINUTES)`、`Crons.hourly(30)`、`Crons.daily(3, 0)`、`Crons.weekly(DayOfWeek.FRIDAY, 18, 0)`、`Crons.monthly(1, 9, 30)`。注解中不支持方法调用，这些方法仅用于下文 `JobDefinition` 的写法。数值超出范围时抛出 `IllegalArgumentException`。

## 定义任务：JobDefinition bean

任务在运行时确定（名称、定时表达式来自数据库或配置）时，声明一个 `JobDefinition` bean，Starter 按类型自动注册：

```java
@Bean
JobDefinition cleanupJob(CleanupService service) {
    return JobDefinition.builder()
            .name("tmp.cleanup")
            .title("清理临时文件")
            .cron(cronFromConfig)
            .timeout(Duration.ofMinutes(5))
            .blockStrategy(BlockStrategy.DISCARD)
            .retryCount(2)
            .retryInterval(Duration.ofSeconds(30))
            .handler(ctx -> service.clean(ctx.param(), ctx.logger()))
            .build();
}
```

`Handler` 的签名为 `String handle(JobContext ctx) throws Exception`，写法和限制与注解相同。

## 任务上下文

`JobContext`：

| 方法 | 说明 |
| --- | --- |
| `jobName()` | 任务名 |
| `param()` | 本次执行的参数 |
| `attempt()` | 第几次尝试，`0` 为第一次 |
| `shardIndex()` / `shardTotal()` | 分片广播时为分片序号（从 `0` 起）和分片总数；非分片广播的执行均为 `0` |
| `runId()` | 中心生成的本次执行 id，用于在控制台查询日志 |
| `logger()` | 向控制台推送日志，`info` / `warn` / `error` / `debug`，写法为先消息、后跟若干「键, 值」 |
| `isCancelled()` | 本次执行是否已被取消（超时、被终止、执行器正在关闭） |
| `throwIfCancelled()` | 已取消时抛出 `JobCancelledException` |
| `deadlineMillis()` | 超时时间点，无超时为 `0` |

日志写法：

```java
ctx.logger().info("开始问好", "参数", ctx.param());
// 控制台里显示：开始问好 参数=世界
```

每次执行最多保留 20000 行，每行最多 8KB，超出部分截断。执行结果最多 64KB，错误信息最多 4KB。

## 取消

超时、人工终止或程序退出时，执行器执行三项操作：将 `isCancelled()` 置为 true，**中断任务所在的线程**，向中心上报失败。

因此任务中的等待须可被中断：使用 `Thread.sleep`、可中断的阻塞队列、`await()`，或在循环中定期调用 `ctx.throwIfCancelled()`。

纯计算任务若不检查取消状态：超时后中心已记录为失败，线程需待计算结束后才停止，结果不被采纳。

## 心跳和任务清单

每次心跳携带任务清单，中心将其与已注册的任务比对：

- 代码中存在、中心未注册的任务：应用启用自动注册（`job-center.auto-create: true`）时自动注册。未启用时在控制台创建，应用名和任务名须与代码中一致。
- 代码中和中心均存在的任务：代码中修改的设置同步更新，控制台上修改过的项保持不变。
- 所有在线实例均不再上报的任务（代码中已删除）：标记为「代码中已删除」，不再定时触发，等待手动删除。

中心无法连接时，除任务下发外均不受影响：心跳失败后 10 秒重试，上报中心的日志和结果退避重试，最长 1 小时。

## 部署注意事项

- `job-center.port` 为执行器自身的端口，与业务程序的 `server.port` 无关，选择本机未被占用的端口即可。
- 中心须能访问执行器的端口。容器中的端口无需映射到宿主机，但容器网络内须连通。
- 容器分配的网卡 IP 中心无法访问时，通过 `job-center.advertise` 固定一个可访问的地址。
- 同一台机器上运行多个实例时，端口须不同（`job-center.port=0` 表示自动选择）。

## 不使用 Spring Boot

执行器不依赖 Spring 容器，`JobCenterExecutor` 可单独创建：

```java
JobCenterExecutor executor = new JobCenterExecutor(JobCenterSettings.builder()
        .app("my-app").server("http://job-center:8080").token(TOKEN).build());
executor.register(JobDefinition.builder().name("a").handler(ctx -> "ok").build());
executor.start();
// 退出前
executor.stop();
```

## 开发

```sh
make java-test               # 单元测试
make java-e2e                # 端到端测试：先编译中心，再启动一个 Spring Boot 程序连接运行
make java-test BOOT_VERSION=3.5.8   # 指定 Spring Boot 版本运行
```

编译本 Starter 需要 JDK 11 或更高版本。测试覆盖 JDK 11、17、21，Spring Boot 2.1、2.7、3.5、4.2。
