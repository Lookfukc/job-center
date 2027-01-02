# Java Starter

Java Starter 是 [job-center](../../README.md) 调度中心的 Java 执行器，嵌入业务程序，接收并执行中心下发的任务。
当前版本 0.6.0。
支持 JDK 11 及以上、Spring Boot 2.1 至 4.2，无需修改业务程序的任何依赖。
任务依赖需要调度中心 0.7.1 及以上。

## 引入

Maven：

```xml
<dependency>
    <groupId>io.github.lookfukc</groupId>
    <artifactId>job-center-spring-boot-starter</artifactId>
    <version>0.6.0</version>
</dependency>
```

Gradle：`implementation 'io.github.lookfukc:job-center-spring-boot-starter:0.6.0'`

## 配置

基本配置，写入 `application.yml`：

```yaml
job-center:
  server: http://job-center:8080
  token: 执行器令牌，至少 16 位
  auto-create: true
```

| 配置 | 默认 | 说明 |
| --- | --- | --- |
| `job-center.enabled` | `true` | `false` 时不创建任何 bean，任务注解不生效 |
| `job-center.server` | 空 | 调度中心地址；未配置时执行器不启动，仅在启动日志中输出一次警告 |
| `job-center.app` | `spring.application.name` | 应用名，同一程序的多个实例使用相同的名称 |
| `job-center.token` | 空 | 执行器令牌，与中心的 `executor_token` 相同，至少 16 位 |
| `job-center.port` | `9700` | 执行器监听的端口，0–65535，`0` 表示自动选择空闲端口；1024 以下在 Linux 上需要管理员权限 |
| `job-center.bind` | 空 | 仅监听指定网卡的 IP，空表示监听所有网卡 |
| `job-center.advertise` | 自动获取本机 IP 和端口 | 上报至中心的 `host:port`，须为中心可访问的地址；端口不可为 `0`；修改 `port` 后须同步修改 |
| `job-center.instance-name` | 主机名 | 实例名，仅用于显示 |
| `job-center.version` | 空 | 程序版本，仅用于显示 |
| `job-center.shutdown-timeout` | `10s` | 退出时等待运行中任务结束的最长时间，写法如 `500ms`、`1m30s`、`2h`，仅写数字时按秒计 |
| `job-center.auto-create` | `false` | 代码中存在、中心未注册的任务，上报时自动注册 |
| `job-center.timezone` | 空 | 任务计算定时表达式使用的时区，如 `Asia/Shanghai`，空表示 UTC |
| `job-center.retention-days` | `30` | 执行记录和日志在中心的保留天数，1–3650，`-1` 表示永久保留 |
| `job-center.log-level` | `info` | 任务日志的最低级别：`debug`、`info`、`warn`、`error`；仅在本程序内过滤，不上报至中心 |
| `job-center.max-report-size` | `1` | 单次推送日志、上报结果的请求体上限的数值，与 `max-report-unit` 相乘须在 64KB–16MB 之间；留空或为 `0` 时为默认值 |
| `job-center.max-report-unit` | `MB` | 请求体上限的单位，`KB` 或 `MB`，不区分大小写 |

- `auto-create`、`timezone`、`retention-days` 随心跳上报至中心，可在控制台「执行器」下查看。
  同一程序的多个实例须配置相同的值。
- 配置 `server` 后，其余配置不合法（令牌过短、端口越界、时长格式错误等）时程序启动失败，日志中注明具体配置项。

## 定义任务：方法注解

为 bean 的方法添加 `@JobCenterJob`：

```java
@Component
public class ReportJobs {
    @JobCenterJob(name = "report.daily", title = "日报", cron = "0 0 2 * * *", timeoutSec = 600)
    public String daily(JobContext ctx) throws Exception {
        return reportService.generate(ctx.param()); // 返回值即执行结果，在控制台中查看
    }
}
```

方法须为 bean 的公共实例方法，返回 `void` 或 `String`，参数为空或一个 `JobContext`，可抛出受检异常。
bean 被代理时同样支持。
任务重名时程序启动失败。

| 属性 | 默认 | 说明 |
| --- | --- | --- |
| `name` | 必填 | 任务名：字母、数字、点、下划线、连字符，1–63 位，点不可连续出现或位于首尾 |
| `title` / `description` | 空 | 显示名、说明 |
| `cron` | 空 | 6 位定时表达式（带秒），可用 `Crons` 常量如 `Crons.DAILY`；空表示仅支持手动执行 |
| `param` | 空 | 默认参数 |
| `timeoutSec` | `0` | 超时秒数，`0` 表示不限 |
| `blockStrategy` | `SERIAL` | 上一次未结束时再次触发的处理方式：`SERIAL` 排队、`DISCARD` 丢弃、`COVER` 终止上一次后执行本次、`MERGE` 合并（仅保留一次等待中的触发） |
| `routeStrategy` | `FIRST` | 多个实例时的分配方式：`FIRST` 固定第一个、`ROUND` 轮询、`FAILOVER` 优先上次成功的实例、`SHARD` 分片广播（每个在线实例各执行一次） |
| `retryCount` | `0` | 失败后的重试次数，最多 10 |
| `retryIntervalSec` | `0` | 重试间隔秒数，最多 3600 |
| `upstream` | 空 | 上游任务名，同一应用内的任务，最多 20 个，写法见[任务依赖](#任务依赖) |
| `depMode` | `ALL` | 任务依赖的触发条件：`ALL` 全部上游成功后触发、`ANY` 任一上游成功即触发 |

## 定义任务：JobDefinition bean

任务的名称、定时表达式在运行时确定时，声明一个 `JobDefinition` bean，Starter 按类型自动注册：

```java
@Bean
JobDefinition cleanupJob(CleanupService svc) {
    return JobDefinition.builder().name("tmp.cleanup").cron(cronFromConfig).timeout(Duration.ofMinutes(5))
            .handler(ctx -> svc.clean(ctx.param())).build();
}
```

`Handler` 的签名为 `String handle(JobContext ctx) throws Exception`，属性和限制与注解相同。
`Crons.daily(3, 0)` 等方法仅可用于此处。

## 任务依赖

上游执行成功后下游自动执行，下游无需配置定时表达式。
注解写法：`@JobCenterJob(name = "b", upstream = { "a" }, depMode = DepMode.ANY)`。
`JobDefinition` 写法：`.upstream("a").depMode(DepMode.ANY)`。

- 上游须为同一应用内的任务，按任务名匹配，不可为任务自身；不满足时程序启动失败，日志中注明对应的任务。
- 上游未注册时声明暂不生效，注册后自动生效。
- 互相成环的声明（A 依赖 B，B 又依赖 A）两侧均不生效，在依赖图上标出原因。
- 「上游任务」和「触发条件」分别记录是否在控制台修改过，修改过的以控制台为准，可在控制台恢复为代码中的值。
- 需要调度中心 0.7.1 及以上：更早的中心忽略声明的依赖，不返回错误，程序日志警告一次。

## 任务上下文

任务方法的参数 `JobContext` 提供以下方法：

| 方法 | 说明 |
| --- | --- |
| `jobName()` / `param()` | 任务名、本次执行的参数 |
| `attempt()` | 尝试序号，`0` 表示首次 |
| `shardIndex()` / `shardTotal()` | 分片序号（从 `0` 起）和分片总数，用于划分数据；非分片广播时均为 `0` |
| `runId()` | 中心生成的本次执行 id，用于在控制台查询日志 |
| `logger()` | 向控制台推送日志：`info` / `warn` / `error` / `debug`，参数依次为消息和若干「键, 值」，如 `info("开始问好", "参数", ctx.param())` 显示为「开始问好 参数=世界」 |
| `isCancelled()` | 本次执行是否已被取消（超时、被终止、执行器关闭中） |
| `throwIfCancelled()` | 已取消时抛出 `JobCancelledException` |
| `deadlineMillis()` | 超时时间点，无超时时为 `0` |

每次执行最多保留 20000 行日志（每行 8 KB），结果 64 KB，错误 4 KB。
未推送的日志随结果上报；超出上限时仅保留开头和结尾，并注明省略的行数。

## 取消

超时、人工终止或程序退出时，执行器将 `isCancelled()` 置为 `true`、中断任务线程，并向中心上报失败。
等待须可被中断（`Thread.sleep`、可中断的阻塞队列、`await()`），或定期调用 `ctx.throwIfCancelled()`。
不检查取消状态的任务，线程在计算结束后停止，结果不被采纳。

## 心跳和任务清单

- 心跳默认 30 秒一次，携带任务清单；中心无法连接时 10 秒后重试；日志和结果的上报退避重试，最长 1 小时。
- 代码中存在、中心未注册的任务：启用 `auto-create` 时自动注册；未启用时在控制台创建，应用名和任务名须与代码一致。
- 代码中和中心均存在的任务：代码中修改过的设置同步更新，控制台修改过的项保持不变。
  所有在线实例均不再上报的任务标记为「代码中已删除」，不再定时触发。

## 部署注意事项

- `job-center.port` 是执行器自身的端口，与业务程序的 `server.port` 无关。
  同一台机器上运行多个实例时端口须各不相同（`0` 表示自动选择）。
- 中心须可访问执行器的端口：容器端口无需映射到宿主机，但容器网络内须连通。
  容器网卡的 IP 中心无法访问时，使用 `job-center.advertise` 固定可访问的地址。

## 不使用 Spring Boot

`JobCenterExecutor` 可脱离 Spring 容器创建，设置通过 `JobCenterSettings.builder()` 填写。
创建后调用 `register(JobDefinition)` 注册任务、`start()` 启动，退出前调用 `stop()`。

## 开发

- `make java-test`：单元测试；`make java-e2e`：端到端测试，先编译中心，再启动一个 Spring Boot 程序连接运行。
- `make java-test BOOT_VERSION=3.5.8`：指定 Spring Boot 版本；编译需要 JDK 11 及以上。
