package io.github.lookfukc.jobcenter;

/** 调用调度中心失败。分为两类：无法连接（网络层），或中心返回了非 200 的应答。 */
final class ApiException extends Exception {
    private static final long serialVersionUID = 1L;

    /** 中心返回的 HTTP 状态码或应答中的 code；无法连接时为 0。 */
    final int status;
    /** 无法连接（连接失败、超时、应答无法解析）。 */
    final boolean transport;

    private ApiException(String message, int status, boolean transport, Throwable cause) {
        super(message, cause);
        this.status = status;
        this.transport = transport;
    }

    static ApiException transport(String message, Throwable cause) {
        return new ApiException("无法连接调度中心: " + message, 0, true, cause);
    }

    static ApiException api(int status, String msg) {
        String text = msg == null || msg.isEmpty() ? "调度中心返回 " + status : "调度中心返回 " + status + ": " + msg;
        return new ApiException(text, status, false, null);
    }

    /** 重试无法恢复的错误：中心明确拒绝（4xx，408 超时和 429 限流除外）。 */
    boolean isFinal() {
        return !transport && status >= 400 && status < 500 && status != 408 && status != 429;
    }

    boolean isNotFound() {
        return !transport && status == 404;
    }
}
