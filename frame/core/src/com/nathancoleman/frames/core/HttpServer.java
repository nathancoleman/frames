package com.nathancoleman.frames.core;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.SocketException;
import java.net.URLDecoder;
import java.nio.charset.Charset;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * A small HTTP/1.1 server: one request per connection, Content-Length bodies only (no chunked
 * uploads; URLSession sends Content-Length for Data uploads). Android has no built-in server, and
 * this keeps the frame app free of third-party code.
 */
public final class HttpServer {
    public static final Charset UTF8 = Charset.forName("UTF-8");

    public interface Handler {
        Response handle(Request req) throws Exception;
    }

    public static final class HttpError extends Exception {
        public final int status;

        public HttpError(int status, String message) {
            super(message);
            this.status = status;
        }
    }

    public static final class Request {
        public final String method;
        public final String path;
        public final Map<String, String> query;
        public final Map<String, String> headers;
        public final byte[] body;
        public final String remoteAddress;
        public Map<String, String> params = new HashMap<>();

        public Request(String method, String path, Map<String, String> query, Map<String, String> headers,
                       byte[] body, String remoteAddress) {
            this.method = method;
            this.path = path;
            this.query = query;
            this.headers = headers;
            this.body = body;
            this.remoteAddress = remoteAddress;
        }

        public String header(String name) {
            return headers.get(name.toLowerCase(Locale.US));
        }

        public Map<String, Object> json() throws HttpError {
            try {
                return Json.parseObject(new String(body, UTF8));
            } catch (RuntimeException e) {
                throw new HttpError(400, "Body must be a JSON object");
            }
        }
    }

    public static final class Response {
        public final int status;
        public final String contentType;
        public final byte[] body;
        public final Map<String, String> headers = new LinkedHashMap<>();

        public Response(int status, String contentType, byte[] body) {
            this.status = status;
            this.contentType = contentType;
            this.body = body;
        }

        public static Response json(int status, Object value) {
            return new Response(status, "application/json; charset=utf-8", Json.write(value).getBytes(UTF8));
        }

        public static Response json(Object value) {
            return json(200, value);
        }

        public static Response error(int status, String message) {
            return json(status, Json.obj("error", message));
        }

        public static Response bytes(String contentType, byte[] body) {
            return new Response(200, contentType, body);
        }

        public static Response empty() {
            return new Response(204, null, new byte[0]);
        }
    }

    /** Routes like "/api/photos/{id}" to handlers. */
    public static final class Router implements Handler {
        private static final class Route {
            final String method;
            final String[] parts;
            final Handler handler;

            Route(String method, String pattern, Handler handler) {
                this.method = method;
                this.parts = pattern.split("/");
                this.handler = handler;
            }
        }

        private final List<Route> routes = new ArrayList<>();

        public Router add(String method, String pattern, Handler handler) {
            routes.add(new Route(method, pattern, handler));
            return this;
        }

        @Override
        public Response handle(Request req) throws Exception {
            String[] parts = req.path.split("/");
            boolean pathMatched = false;
            for (Route r : routes) {
                Map<String, String> params = match(r.parts, parts);
                if (params == null) continue;
                pathMatched = true;
                if (!r.method.equals(req.method)) continue;
                req.params = params;
                return r.handler.handle(req);
            }
            return pathMatched ? Response.error(405, "Method not allowed") : Response.error(404, "Not found");
        }

        private static Map<String, String> match(String[] pattern, String[] path) {
            if (pattern.length != path.length) return null;
            Map<String, String> params = new HashMap<>();
            for (int i = 0; i < pattern.length; i++) {
                String p = pattern[i];
                if (p.startsWith("{") && p.endsWith("}")) {
                    if (path[i].isEmpty()) return null;
                    params.put(p.substring(1, p.length() - 1), path[i]);
                } else if (!p.equals(path[i])) {
                    return null;
                }
            }
            return params;
        }
    }

    private final Handler handler;
    private final long maxBodyBytes;
    private final Log log;
    private ServerSocket socket;
    private ExecutorService pool;

    public interface Log {
        void info(String message);

        void error(String message, Throwable t);
    }

    public HttpServer(Handler handler, long maxBodyBytes, Log log) {
        this.handler = handler;
        this.maxBodyBytes = maxBodyBytes;
        this.log = log;
    }

    public synchronized void start(int port) throws IOException {
        if (socket != null) return;
        ServerSocket s = new ServerSocket();
        s.setReuseAddress(true);
        s.bind(new InetSocketAddress(port));
        socket = s;
        pool = Executors.newFixedThreadPool(4);
        Thread accept = new Thread(new Runnable() {
            @Override
            public void run() {
                acceptLoop();
            }
        }, "http-accept");
        accept.setDaemon(true);
        accept.start();
        log.info("HTTP server listening on port " + s.getLocalPort());
    }

    public synchronized int port() {
        return socket == null ? -1 : socket.getLocalPort();
    }

    public synchronized void stop() {
        if (socket == null) return;
        try {
            socket.close();
        } catch (IOException ignored) {
        }
        pool.shutdownNow();
        socket = null;
        pool = null;
    }

    private void acceptLoop() {
        ServerSocket s;
        synchronized (this) {
            s = socket;
        }
        while (s != null && !s.isClosed()) {
            try {
                final Socket client = s.accept();
                client.setSoTimeout(30000);
                pool.execute(new Runnable() {
                    @Override
                    public void run() {
                        serve(client);
                    }
                });
            } catch (SocketException e) {
                return; // closed
            } catch (IOException e) {
                log.error("accept failed", e);
            }
        }
    }

    private void serve(Socket client) {
        try {
            InputStream in = client.getInputStream();
            OutputStream out = client.getOutputStream();
            Response res;
            Request req = null;
            try {
                req = read(in, client.getInetAddress().getHostAddress());
                res = handler.handle(req);
            } catch (HttpError e) {
                res = Response.error(e.status, e.getMessage());
            } catch (Exception e) {
                log.error("request failed", e);
                res = Response.error(500, "Internal error");
            }
            write(out, res, req != null && "HEAD".equals(req.method));
        } catch (IOException e) {
            // client went away
        } finally {
            try {
                client.close();
            } catch (IOException ignored) {
            }
        }
    }

    private Request read(InputStream in, String remote) throws IOException, HttpError {
        String requestLine = readLine(in);
        if (requestLine == null || requestLine.isEmpty()) throw new HttpError(400, "Empty request");
        String[] rl = requestLine.split(" ");
        if (rl.length < 2) throw new HttpError(400, "Bad request line");
        Map<String, String> headers = new HashMap<>();
        String line;
        int count = 0;
        while ((line = readLine(in)) != null && !line.isEmpty()) {
            if (++count > 100) throw new HttpError(431, "Too many headers");
            int colon = line.indexOf(':');
            if (colon > 0) {
                headers.put(line.substring(0, colon).trim().toLowerCase(Locale.US), line.substring(colon + 1).trim());
            }
        }
        if (headers.containsKey("transfer-encoding")) throw new HttpError(411, "Send Content-Length, not chunked");
        long length = 0;
        if (headers.containsKey("content-length")) {
            try {
                length = Long.parseLong(headers.get("content-length"));
            } catch (NumberFormatException e) {
                throw new HttpError(400, "Bad Content-Length");
            }
        }
        if (length > maxBodyBytes) throw new HttpError(413, "Body too large");
        byte[] body = new byte[(int) length];
        int off = 0;
        while (off < length) {
            int n = in.read(body, off, (int) length - off);
            if (n < 0) throw new HttpError(400, "Body ended early");
            off += n;
        }
        String target = rl[1];
        String path = target;
        Map<String, String> query = new HashMap<>();
        int q = target.indexOf('?');
        if (q >= 0) {
            path = target.substring(0, q);
            for (String pair : target.substring(q + 1).split("&")) {
                if (pair.isEmpty()) continue;
                int eq = pair.indexOf('=');
                String k = eq >= 0 ? pair.substring(0, eq) : pair;
                String v = eq >= 0 ? pair.substring(eq + 1) : "";
                query.put(URLDecoder.decode(k, "UTF-8"), URLDecoder.decode(v, "UTF-8"));
            }
        }
        return new Request(rl[0].toUpperCase(Locale.US), path, query, headers, body, remote);
    }

    private static String readLine(InputStream in) throws IOException {
        ByteArrayOutputStream buf = new ByteArrayOutputStream();
        int c;
        while ((c = in.read()) != -1) {
            if (c == '\n') break;
            if (c != '\r') buf.write(c);
            if (buf.size() > 8192) throw new IOException("Line too long");
        }
        if (c == -1 && buf.size() == 0) return null;
        return new String(buf.toByteArray(), UTF8);
    }

    private static void write(OutputStream out, Response res, boolean head) throws IOException {
        StringBuilder sb = new StringBuilder();
        sb.append("HTTP/1.1 ").append(res.status).append(' ').append(reason(res.status)).append("\r\n");
        if (res.contentType != null) sb.append("Content-Type: ").append(res.contentType).append("\r\n");
        sb.append("Content-Length: ").append(res.body.length).append("\r\n");
        sb.append("Connection: close\r\n");
        for (Map.Entry<String, String> h : res.headers.entrySet()) {
            sb.append(h.getKey()).append(": ").append(h.getValue()).append("\r\n");
        }
        sb.append("\r\n");
        out.write(sb.toString().getBytes(UTF8));
        if (!head) out.write(res.body);
        out.flush();
    }

    private static String reason(int status) {
        switch (status) {
            case 200: return "OK";
            case 201: return "Created";
            case 202: return "Accepted";
            case 204: return "No Content";
            case 400: return "Bad Request";
            case 401: return "Unauthorized";
            case 404: return "Not Found";
            case 405: return "Method Not Allowed";
            case 409: return "Conflict";
            case 411: return "Length Required";
            case 413: return "Payload Too Large";
            case 415: return "Unsupported Media Type";
            case 429: return "Too Many Requests";
            default: return status >= 500 ? "Server Error" : "Status";
        }
    }
}
