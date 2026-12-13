import Foundation

/// Answers URLSession requests from a test's handler and records what was sent.
final class StubURLProtocol: URLProtocol {
    struct Response {
        var status: Int = 200
        var body: Data = Data()
        var headers: [String: String] = ["Content-Type": "application/json"]

        static func json(_ text: String, status: Int = 200) -> Response {
            Response(status: status, body: Data(text.utf8))
        }
    }

    /// A request as sent, with its body read back out of the stream.
    struct Sent {
        var request: URLRequest
        var body: Data

        var json: [String: Any]? {
            (try? JSONSerialization.jsonObject(with: body)) as? [String: Any]
        }
    }

    nonisolated(unsafe) static var handler: (URLRequest) throws -> Response = { _ in Response(status: 404) }
    nonisolated(unsafe) static var sent: [Sent] = []
    private static let lock = NSLock()

    static func reset(_ handler: @escaping (URLRequest) throws -> Response) {
        lock.withLock {
            self.handler = handler
            sent = []
        }
    }

    static var requests: [Sent] { lock.withLock { sent } }

    static func session() -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [StubURLProtocol.self]
        return URLSession(configuration: config)
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        let body = request.httpBody ?? request.httpBodyStream.map(Self.read) ?? Data()
        let handler = Self.lock.withLock {
            Self.sent.append(Sent(request: request, body: body))
            return Self.handler
        }
        do {
            let response = try handler(request)
            let http = HTTPURLResponse(url: request.url!, statusCode: response.status, httpVersion: "HTTP/1.1", headerFields: response.headers)!
            client?.urlProtocol(self, didReceive: http, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: response.body)
            client?.urlProtocolDidFinishLoading(self)
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }

    override func stopLoading() {}

    private static func read(_ stream: InputStream) -> Data {
        stream.open()
        defer { stream.close() }
        var data = Data()
        var buffer = [UInt8](repeating: 0, count: 16 * 1024)
        while stream.hasBytesAvailable {
            let n = stream.read(&buffer, maxLength: buffer.count)
            if n <= 0 { break }
            data.append(buffer, count: n)
        }
        return data
    }
}
