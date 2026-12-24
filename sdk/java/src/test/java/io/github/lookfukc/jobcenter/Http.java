package io.github.lookfukc.jobcenter;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;

/** 测试里发 HTTP 请求的小工具：返回 {状态码, 应答正文}。headers 是「名字, 值」成对给的。 */
final class Http {
    private Http() {
    }

    static String[] call(String method, String url, String body, String... headers) throws IOException {
        HttpURLConnection conn = (HttpURLConnection) new URL(url).openConnection();
        conn.setConnectTimeout(3000);
        conn.setReadTimeout(15000);
        conn.setRequestMethod(method);
        for (int i = 0; i + 1 < headers.length; i += 2) {
            conn.setRequestProperty(headers[i], headers[i + 1]);
        }
        byte[] payload = body == null ? null : body.getBytes(StandardCharsets.UTF_8);
        if (payload != null) {
            conn.setDoOutput(true);
            conn.setRequestProperty("Content-Type", "application/json; charset=utf-8");
            // 不开 streaming：带请求体的流式请求碰到 401/407 时，JDK 内部会抛异常并丢掉应答正文。
            try (OutputStream out = conn.getOutputStream()) {
                out.write(payload);
            }
        }
        int status = conn.getResponseCode();
        InputStream in = status >= 400 ? conn.getErrorStream() : conn.getInputStream();
        String text;
        try {
            text = read(in);
        } finally {
            if (in != null) {
                in.close();
            }
            conn.disconnect();
        }
        return new String[] { String.valueOf(status), text };
    }

    static String read(InputStream in) throws IOException {
        if (in == null) {
            return "";
        }
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        while ((n = in.read(buf)) != -1) {
            out.write(buf, 0, n);
        }
        return new String(out.toByteArray(), StandardCharsets.UTF_8);
    }
}
