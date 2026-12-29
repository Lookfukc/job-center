# Java Starter

加一个依赖、配三行，Spring Boot 程序里的方法就是 job-center 调度中心里的任务。

一个 jar，JDK 11 起能用，Spring Boot 2.1 到 4.2 都能接，不用改业务的任何依赖。

## 它替你做了什么

- 启动时扫出打了 `@JobCenterJob` 的方法和 `JobDefinition` bean，登记到执行器，不用另外注册。
- 执行器自己开一个端口（默认 9700），接中心发下来的执行、终止、状态查询。和业务程序的端口没关系，不占它的线程，也不经过它的拦截器和安全配置。
- 按中心规定的间隔报心跳（默认 30 秒一次），带上任务清单。
- 中心发来执行就跑：按任务的阻塞策略排队、丢弃或者并行，超时了自动取消并报失败。
- 任务里写的日志攒一攒再推（2 秒或者 64 行），结果报给中心；报不出去就退避重试，最多重试 1 小时。
- 程序退出时等正在跑的任务收尾（默认最多 10 秒），没跑完的按失败报给中心。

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
  token: 一串至少 16 位的字符        # 和中心的 executor_token 是同一个值
  auto-create: true                 # 可选：代码里的任务报上来就自动建档
  timezone: Asia/Shanghai           # 可选：任务按哪个时区算，不写是 UTC
```

`server` 不写，执行器不启动，只在启动日志里警告一次。本地开发、跑单元测试可以这样关掉。

| 配置 | 默认 | 说明 |
| --- | --- | --- |
| `job-center.enabled` | `true` | `false` 时什么都不创建，任务注解不生效 |
| `job-center.server` | 空 | 调度中心地址 |
| `job-center.app` | `spring.application.name` | 应用名。同一个程序的几个实例用同一个名字，中心按它分组、按它分配执行 |
| `job-center.token` | 空 | 执行器接入令牌，至少 16 位 |
| `job-center.port` | `9700` | 执行器监听的端口，0–65535。`0` 表示随便挑一个空闲的；1024 以下的端口在 Linux 上要用管理员权限才能监听。换了端口，`job-center.advertise` 里的端口要跟着改成一样的 |
| `job-center.bind` | 空 | 只监听某块网卡的 IP，不写表示所有网卡 |
| `job-center.advertise` | 自动取本机 IP 和端口 | 报给中心的地址（`host:port`），必须是中心能访问到的。端口写 1–65535，不能写 `0` |
| `job-center.instance-name` | 主机名 | 实例名，只用来显示 |
| `job-center.version` | 空 | 程序版本，只用来显示 |
| `job-center.shutdown-timeout` | `10s` | 退出时最多等正在跑的任务多久。写法如 `500ms`、`1m30s`、`2h`，只写数字按秒算 |
| `job-center.auto-create` | `false` | 代码里有、中心没有的任务，报上来时自动建档 |
| `job-center.timezone` | 空 | 这个应用的任务按哪个时区算时间表，如 `Asia/Shanghai`。空是 UTC |
| `job-center.retention-days` | `30` | 这个应用的执行记录和日志在中心保留多少天，1–3650；`-1` 一直留着 |
| `job-center.log-level` | `info` | 任务的执行日志报到中心的最低级别：`debug`、`info`、`warn`、`error` |

最后四项是这个应用在调度中心那边的设置，随心跳报给中心，在中心的「执行器」页上看得到。
同一个程序的几个实例要写成一样的值：中心按最后收到的那次心跳算。

`server` 设了、别的配置不合法（令牌太短、端口越界、时长写错、时区名不认识、保留天数越界），程序启动失败，日志里写明是哪一项。

## 写任务：方法上打注解

```java
@Component
public class ReportJobs {

    @JobCenterJob(name = "report.daily", title = "日报", cron = "0 0 2 * * *", timeoutSec = 600)
    public String daily(JobContext ctx) throws Exception {
        ctx.logger().info("开始生成", "日期", LocalDate.now());
        String path = reportService.generate(ctx.param());
        return path;                       // 返回值就是执行结果，在控制台里能看到
    }
}
```

方法的要求：

- 公共的实例方法，返回 `void` 或 `String`，参数是空或者一个 `JobContext`，可以抛受检异常。
- bean 被代理了也没关系（`@Transactional` 这类），调用时走的是代理，事务照样生效。

注解的选项：

| 选项 | 默认 | 说明 |
| --- | --- | --- |
| `name` | 必填 | 任务名，字母、数字、点、下划线、连字符，1–63 位 |
| `title` / `description` | 空 | 显示名、说明 |
| `cron` | 空 | 6 位的定时表达式（带秒）。空表示只能手工触发 |
| `param` | 空 | 默认参数 |
| `timeoutSec` | `0` | 超时秒数，`0` 不限 |
| `blockStrategy` | `SERIAL` | 上一次还没跑完时又到点了怎么办：`SERIAL` 排队、`DISCARD` 丢弃、`COVER` 终止上一次再跑、`MERGE` 合并（见下面） |
| `routeStrategy` | `FIRST` | 多个实例时给谁：`FIRST` 固定给第一个、`ROUND` 轮流、`FAILOVER` 优先给上次成功的那个、`SHARD` 分片广播（见下面） |
| `retryCount` | `0` | 失败后重试几次，最多 10 |
| `retryIntervalSec` | `0` | 重试间隔秒数，最多 3600 |

两个任务重名，程序启动失败。

**`MERGE`（合并）**：最多留一次在等。已经有一次在等着跑时，新的触发不另排一条，而是并进那一条，按最新的一次算（触发时间、参数、操作人都是最新那次触发的）。适合「跑一次就把所有积压的处理掉」的任务：连续触发三次，最后只多跑一次。

**`SHARD`（分片广播）**：每次触发，上报了这个任务的在线实例每个跑一份，各带一个分片号。每一次执行在控制台上是一条普通的执行记录，各自记日志和结果；其中一片失败只重试这一片，片号不变。任务按分片号把数据分开，每个实例只处理落在自己这一片上的：

```java
@JobCenterJob(name = "rebuild-index", title = "重建索引", routeStrategy = RouteStrategy.SHARD)
String rebuildIndex(JobContext ctx) throws Exception {
    int index = ctx.shardIndex(); // 第几片，从 0 起
    int total = ctx.shardTotal(); // 这次分成了几片
    ctx.logger().info("处理自己这一片", "分片", index + "/" + total);

    int n = 0;
    for (int i = 0; i < ids.size(); i++) {
        if (i % total != index) {
            continue; // 别的实例那一片
        }
        ctx.throwIfCancelled();
        service.rebuild(ids.get(i));
        n++;
    }
    return "重建了 " + n + " 条";
}
```

实例上线、下线之后，下一次触发按当时的实例数重新分片，所以 `shardTotal()` 每次执行都可能不一样，不要存起来。只有一个实例在线时它分到唯一的一片（`0/1`）。

`cron` 不想手写时用 `Crons` 里的常量：`Crons.HOURLY` 每小时整点、`Crons.DAILY` 每天 0 点、`Crons.WEEKLY` 每周一 0 点、`Crons.MONTHLY` 每月 1 号 0 点、`Crons.YEARLY` 每年 1 月 1 日 0 点，例如 `cron = Crons.DAILY`。时刻要自己定的用 `Crons` 的方法：`Crons.every(10, TimeUnit.MINUTES)`、`Crons.hourly(30)`、`Crons.daily(3, 0)`、`Crons.weekly(DayOfWeek.FRIDAY, 18, 0)`、`Crons.monthly(1, 9, 30)`。注解里放不了方法调用，所以这些方法只能用在下面 `JobDefinition` 的写法里。数超出范围会抛 `IllegalArgumentException`。

## 写任务：JobDefinition bean

任务是运行时才定下来的（名字、cron 来自数据库或配置），就声明一个 `JobDefinition` bean，Starter 会按类型自动登记：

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

`Handler` 是 `String handle(JobContext ctx) throws Exception`，写法、限制和注解一样。

## 任务里能拿到什么

`JobContext`：

| 方法 | 说明 |
| --- | --- |
| `jobName()` | 任务名 |
| `param()` | 这次执行的参数 |
| `attempt()` | 第几次尝试，`0` 是第一次 |
| `shardIndex()` / `shardTotal()` | 分片广播时是第几片（从 `0` 起）、这次分成几片；不是分片广播的执行都是 `0` |
| `runId()` | 中心生成的这次执行的 id，拿它去控制台查日志 |
| `logger()` | 往控制台推日志，`info` / `warn` / `error` / `debug`，写法是先消息、后面跟一串「键, 值」 |
| `isCancelled()` | 这次执行是不是已经被取消（超时、被终止、执行器正在关闭） |
| `throwIfCancelled()` | 取消了就抛 `JobCancelledException` |
| `deadlineMillis()` | 超时的时间点，没有超时是 `0` |

日志的写法：

```java
ctx.logger().info("开始问好", "参数", ctx.param());
// 控制台里显示：开始问好 参数=世界
```

每次执行最多留 20000 行，一行最多 8KB，超出的截断。执行结果最多 64KB，错误信息最多 4KB。

## 取消是怎么回事

超时、被人工终止、程序退出，执行器会做三件事：把 `isCancelled()` 置为 true，**打断任务所在的线程**，向中心报失败。

所以任务里的等待要能被打断：`Thread.sleep`、可中断的阻塞队列、`await()`，或者循环里时不时调一下 `ctx.throwIfCancelled()`。

纯计算的任务不检查取消的话：到点之后中心已经记成失败了，线程要等它自己算完才停，结果不会被采纳。

## 心跳和任务清单

每次心跳都带上任务清单，中心拿它和档案对一遍：

- 代码里有、中心没有的任务：这个应用开了自动建档（`job-center.auto-create: true`）才会建出来。没开就在控制台建，应用名和任务名要和代码里一致。
- 两边都有的任务：代码里改了的设置跟着改，控制台上改过的项留着不动。
- 在线的实例都不再上报的任务（代码里删掉了）：标成已失踪，停掉定时触发，等人删档案。

中心连不上不影响任务下发以外的任何事：心跳失败后 10 秒重试，往中心报的日志和结果退避重试最多 1 小时。

## 部署时注意

- `job-center.port` 是执行器自己的端口，和业务程序的 `server.port` 无关，选一个本机没被占用的就行。
- 中心要能访问到执行器的端口。容器里多个端口不用映射到宿主机，但容器网络内要通。
- 容器拿到的网卡 IP 中心访问不到时，用 `job-center.advertise` 写死一个能通的地址。
- 同一台机器上起多个实例时，端口要错开（`job-center.port=0` 让它随便挑）。

## 不用 Spring Boot

执行器本身不依赖 Spring 容器，`JobCenterExecutor` 可以单独 new：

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
make java-e2e                # 连同端到端：先编译中心，再起一个真的 Spring Boot 程序连上去跑
make java-test BOOT_VERSION=3.5.8   # 换一个 Spring Boot 版本跑
```

编译这个 Starter 自己要 JDK 11 或更新。测试覆盖 JDK 11、17、21，Spring Boot 2.1、2.7、3.5、4.2。
