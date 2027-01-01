package io.github.lookfukc.jobcenter;

import org.junit.jupiter.api.Test;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** 调用调度中心的 HTTP 客户端：令牌比较、停止推送与关闭时不等在途请求超时。 */
class CenterClientTest {
    private static final String TOKEN = "0123456789abcdef";

    @Test
    void tokensAreComparedByTheirBytesAndNullNeverMatches() {
        assertTrue(CenterClient.tokenMatches(TOKEN, TOKEN));
        assertTrue(CenterClient.tokenMatches("", ""), "空串与空串相等");
        assertTrue(CenterClient.tokenMatches("令牌-ε", "令牌-ε"), "按 UTF-8 字节比较");
        assertFalse(CenterClient.tokenMatches(TOKEN, "0123456789abcdee"), "最后一个字节不同");
        assertFalse(CenterClient.tokenMatches(TOKEN, "1123456789abcdef"), "第一个字节不同");
        assertFalse(CenterClient.tokenMatches(TOKEN, TOKEN + "0"), "长度不同");
        assertFalse(CenterClient.tokenMatches(TOKEN, TOKEN.substring(1)), "长度不同");
        assertFalse(CenterClient.tokenMatches(TOKEN, null));
        assertFalse(CenterClient.tokenMatches(null, TOKEN));
        assertFalse(CenterClient.tokenMatches("", TOKEN));
        assertFalse(CenterClient.tokenMatches("令牌", "令牌x"));
    }

    @Test
    void stoppingPushesEndsAStuckPushAtOnceButReportsStillGoThrough() throws Exception {
        FakeCenter center = new FakeCenter();
        CountDownLatch release = new CountDownLatch(1);
        CountDownLatch arrived = new CountDownLatch(1);
        center.on("/runs/r-1/logs", req -> {
            arrived.countDown();
            awaitRelease(release);
            return FakeCenter.Response.OK;
        });
        CenterClient client = new CenterClient(center.baseUrl(), TOKEN);
        try {
            AtomicReference<ApiException> failure = new AtomicReference<>();
            Thread pusher = new Thread(() -> {
                try {
                    client.pushLogs("r-1", oneLine());
                } catch (ApiException e) {
                    failure.set(e);
                }
            }, "pusher");
            pusher.setDaemon(true);
            pusher.start();
            assertTrue(arrived.await(10, TimeUnit.SECONDS), "推送应到达中心并卡在那里");

            long before = System.currentTimeMillis();
            client.stopPushes();
            pusher.join(5000);
            assertFalse(pusher.isAlive(), "停止推送后卡住的推送应立即结束");
            assertTrue(System.currentTimeMillis() - before < 3000, "不应等推送超时");
            assertNotNull(failure.get(), "被切断的推送按无法连接处理");
            assertFalse(failure.get().isFinal());

            // 结果上报不受影响：执行器关闭时还要上报未完成的任务
            assertDoesNotThrow(() -> client.report("r-1", Collections.<String, Object>emptyMap()));
            assertEquals(1, center.count("/executor/runs/r-1/report"));
            // 新的推送立即失败，不再发出
            ApiException e = assertThrows(ApiException.class, () -> client.pushLogs("r-1", oneLine()));
            assertFalse(e.isFinal());
            assertTrue(e.getMessage().contains("关闭"), e.getMessage());
            assertEquals(1, center.count("/executor/runs/r-1/logs"), "停止推送后新的推送不再发出");
        } finally {
            release.countDown();
            client.close();
            center.close();
        }
    }

    @Test
    void closingEndsInFlightCallsAtOnceAndRefusesNewOnes() throws Exception {
        FakeCenter center = new FakeCenter();
        CountDownLatch release = new CountDownLatch(1);
        CountDownLatch arrived = new CountDownLatch(1);
        center.on(FakeCenter.HEARTBEAT, req -> {
            arrived.countDown();
            awaitRelease(release);
            return FakeCenter.Response.OK;
        });
        CenterClient client = new CenterClient(center.baseUrl(), TOKEN);
        try {
            AtomicReference<ApiException> failure = new AtomicReference<>();
            Thread beater = new Thread(() -> {
                try {
                    client.heartbeat(Collections.<String, Object>emptyMap());
                } catch (ApiException e) {
                    failure.set(e);
                }
            }, "beater");
            beater.setDaemon(true);
            beater.start();
            assertTrue(arrived.await(10, TimeUnit.SECONDS), "心跳应到达中心并卡在那里");

            long before = System.currentTimeMillis();
            client.close();
            beater.join(5000);
            assertFalse(beater.isAlive(), "关闭后卡住的请求应立即结束");
            assertTrue(System.currentTimeMillis() - before < 3000, "不应等请求超时");
            assertNotNull(failure.get());

            ApiException e = assertThrows(ApiException.class, () -> client.heartbeat(Collections.<String, Object>emptyMap()));
            assertFalse(e.isFinal());
            assertTrue(e.getMessage().contains("关闭"), e.getMessage());
            assertEquals(1, center.count(FakeCenter.HEARTBEAT), "关闭后新的请求不再发出");
        } finally {
            release.countDown();
            center.close();
        }
    }

    @Test
    void versionsCompareOnMajorMinorPatchAndUnknownOnesNeverCountAsOld() {
        assertTrue(CenterClient.versionBelow("0.7.0", CenterClient.MIN_VERSION_FOR_DEPS));
        assertTrue(CenterClient.versionBelow("0.7", CenterClient.MIN_VERSION_FOR_DEPS), "缺的 patch 按 0");
        assertTrue(CenterClient.versionBelow("v0.6.9-beta", CenterClient.MIN_VERSION_FOR_DEPS), "前导 v 和 - 之后的内容忽略");
        assertFalse(CenterClient.versionBelow("0.7.1", CenterClient.MIN_VERSION_FOR_DEPS));
        assertFalse(CenterClient.versionBelow("v0.7.1-rc1", CenterClient.MIN_VERSION_FOR_DEPS));
        assertFalse(CenterClient.versionBelow("0.8.0", CenterClient.MIN_VERSION_FOR_DEPS));
        assertFalse(CenterClient.versionBelow("1.0.0", CenterClient.MIN_VERSION_FOR_DEPS));
        assertFalse(CenterClient.versionBelow("dev", CenterClient.MIN_VERSION_FOR_DEPS), "解析不出来视为未知");
        assertFalse(CenterClient.versionBelow("", CenterClient.MIN_VERSION_FOR_DEPS));
        assertFalse(CenterClient.versionBelow(null, CenterClient.MIN_VERSION_FOR_DEPS));
        assertEquals(CenterClient.versionCode("0.7.1"), CenterClient.versionCode("v0.7.1-release"));
        assertEquals(-1, CenterClient.versionCode("dev"));
    }

    @Test
    void oldCenterGetsOneWarningPerProcessOnlyWhenJobsDeclareUpstream() throws Exception {
        FakeCenter center = new FakeCenter();
        CenterClient client = new CenterClient(center.baseUrl(), TOKEN);
        CenterClient.resetVersionWarning();
        try {
            Map<String, Object> withDeps = heartbeatPayload(Map.of("name", "a", "upstream", List.of("b")));
            Map<String, Object> without = heartbeatPayload(Map.of("name", "a"));

            // 没有任务声明上游：中心再旧也不警告
            assertFalse(client.noteCenterVersion("0.7.0", without));
            assertFalse(client.noteCenterVersion(null, without));

            // 版本过低或缺失（0.7.1 之前的中心不带 version）：警告，整个进程只打一次
            assertTrue(client.noteCenterVersion("0.7.0", withDeps), "版本过低");
            assertFalse(client.noteCenterVersion("0.7.0", withDeps), "只打一次");
            CenterClient.resetVersionWarning();
            assertTrue(client.noteCenterVersion(null, withDeps), "版本缺失");
            assertFalse(client.noteCenterVersion("0.6.0", withDeps), "只打一次");

            // 版本正常或无法解析：不警告
            CenterClient.resetVersionWarning();
            assertFalse(client.noteCenterVersion("0.7.1", withDeps));
            assertFalse(client.noteCenterVersion("v0.8.0-rc1", withDeps));
            assertFalse(client.noteCenterVersion("dev", withDeps), "解析不出来视为未知");
            assertTrue(client.noteCenterVersion("v0.6.9-beta", withDeps), "前面的都没打过");

            // 心跳应答里的 version 走同一条路，心跳照常返回间隔
            CenterClient.resetVersionWarning();
            center.version = "0.7.0";
            long sec = client.heartbeat(withDeps);
            assertFalse(client.noteCenterVersion("0.7.0", withDeps), "心跳应答版本过低时已打过");
            CenterClient.resetVersionWarning();
            center.version = null;
            assertEquals(sec, client.heartbeat(withDeps));
            assertFalse(client.noteCenterVersion("0.7.0", withDeps), "心跳应答没有 version 时已打过");
            CenterClient.resetVersionWarning();
            center.version = "0.7.1";
            assertEquals(sec, client.heartbeat(withDeps));
            assertEquals(sec, client.heartbeat(without));
            assertTrue(client.noteCenterVersion("0.7.0", withDeps), "心跳应答版本正常时没打过");
        } finally {
            CenterClient.resetVersionWarning();
            client.close();
            center.close();
        }
    }

    private static Map<String, Object> heartbeatPayload(Map<String, Object>... jobs) {
        return Map.of("app", "demo", "jobs", List.of(jobs));
    }

    private static List<Object> oneLine() {
        List<Object> lines = new ArrayList<>();
        lines.add(Map.of("at", "2026-01-01T00:00:00+08:00", "level", "info", "message", "x"));
        return lines;
    }

    private static void awaitRelease(CountDownLatch release) {
        try {
            release.await(30, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }
}
