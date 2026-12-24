package io.github.lookfukc.jobcenter;

/** 调调度中心出错了。要么没联系上（网络层），要么中心回了一个不是 200 的答复。 */
final class ApiException extends Exception {
    private static final long serialVersionUID = 1L;

    /** 中心回的 HTTP 状态码或应答里的 code；没联系上时是 0。 */
    final int status;
    /** 没联系上（连接失败、超时、应答读不出来）。 */
    final boolean transport;

    private ApiException(String message, int status, boolean transport, Throwable cause) {
        super(message, cause);
        this.status = status;
        this.transport = transport;
    }

    static ApiException transport(String message, Throwable cause) {
        return new ApiException("联系不上调度中心: " + message, 0, true, cause);
    }

    static ApiException api(int status, String msg) {
        String text = msg == null || msg.isEmpty() ? "调度中心回了 " + status : "调度中心回了 " + status + ": " + msg;
        return new ApiException(text, status, false, null);
    }

    /** 这个错再试也没用：中心明确拒绝了（4xx，但 408 超时和 429 太忙不算）。 */
    boolean isFinal() {
        return !transport && status >= 400 && status < 500 && status != 408 && status != 429;
    }

    boolean isNotFound() {
        return !transport && status == 404;
    }
}
