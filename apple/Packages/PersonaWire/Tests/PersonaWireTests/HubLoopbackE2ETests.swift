import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
#if canImport(Glibc)
import Glibc
#endif
import Testing
@testable import PersonaWire

/// End-to-end HTTP checks against the repository mock hub (`scripts/mock/mock_hub.py`) and
/// adversarial wire-decoding crash-safety tests that run natively on both Linux and macOS.
@Suite struct HubLoopbackE2ETests {
    @Test func adversarialWirePayloadsNeverCrashDecoders() throws {
        let malformed: [Data] = [
            Data(),
            Data("{".utf8),
            Data("[]".utf8),
            Data("null".utf8),
            Data(#"{"sections":"not-an-array","model":123}"#.utf8),
            Data((String(repeating: "{\"a\":", count: 64) + "1" + String(repeating: "}", count: 64)).utf8),
            Data([0xFF, 0xFE, 0x00, 0x80]),
        ]
        for payload in malformed {
            _ = ExtensionV14Bindings.decodeView(from: payload)
            _ = ExtensionV14Bindings.extractViewBindings(from: payload)
            _ = try? JSON.decoder.decode(JSONValue.self, from: payload)
        }

        // Cloudflare Access guard must strip tokens on cross-origin redirects and detect HTML blocks.
        let hub = try #require(URL(string: "https://hub.example.test:8443"))
        let access = try #require(HubAccess(clientID: "cid", clientSecret: "csecret"))
        var request = URLRequest(url: try #require(URL(string: "https://hub.example.test:8443/api/v1/sessions")))
        CloudflareAccess.apply(access, to: &request, hub: hub)
        #expect(request.value(forHTTPHeaderField: CloudflareAccess.idHeader) == "cid")
        #expect(request.value(forHTTPHeaderField: CloudflareAccess.secretHeader) == "csecret")

        let crossOrigin = URLRequest(url: try #require(URL(string: "https://evil.example.test/steal")))
        #expect(CloudflareAccess.follow(crossOrigin, from: request) == nil)
        let accessLogin = URLRequest(url: try #require(URL(string: "https://team.cloudflareaccess.com/cdn-cgi/access/login")))
        #expect(CloudflareAccess.follow(accessLogin, from: request) == nil)

        let blockedResp = try #require(HTTPURLResponse(
            url: hub,
            statusCode: 403,
            httpVersion: nil,
            headerFields: ["Content-Type": "text/html; charset=utf-8", "CF-RAY": "abc-123"]
        ))
        #expect(CloudflareAccess.blocked(blockedResp, body: Data()))
        #expect(throws: CloudflareAccessError(tokenSent: true)) {
            try CloudflareAccessError.check(blockedResp, body: Data(), access: access)
        }
    }

    @Test func liveMockHubHealthAuthSessionsAndTodosRoundTrip() async throws {
        let env = ProcessInfo.processInfo.environment
        let required = env["PERSONA_E2E_HUB_REQUIRED"] == "1"
        guard let rawBase = env["PERSONA_E2E_HUB_URL"], !rawBase.isEmpty else {
            #expect(!required, "PERSONA_E2E_HUB_REQUIRED=1 requires PERSONA_E2E_HUB_URL to be set")
            return
        }
        let baseURL = try #require(URL(string: rawBase))
        let token = env["PERSONA_E2E_HUB_TOKEN"] ?? "mock"

        // 1. Health check endpoint is open and returns structured capability metadata.
        let healthReq = URLRequest(url: baseURL.appendingPathComponent("api/v1/health"))
        let (healthData, healthHTTP) = try await Self.sendHTTP(healthReq)
        #expect(healthHTTP.statusCode == 200)
        #expect(!CloudflareAccess.blocked(healthHTTP, body: healthData))
        let healthJSON = try JSON.decoder.decode(JSONValue.self, from: healthData)
        #expect(healthJSON["ok"]?.bool == true)
        let features = healthJSON["features"]?.array ?? []
        #expect(!features.isEmpty)

        // 2. When a pair token is enforced, unauthenticated /api/v1/sessions must be rejected with 401.
        if !token.isEmpty {
            let unauthReq = URLRequest(url: baseURL.appendingPathComponent("api/v1/sessions"))
            let (_, unauthHTTP) = try await Self.sendHTTP(unauthReq)
            #expect(unauthHTTP.statusCode == 401)
        }

        // 3. Authenticated /api/v1/sessions and /api/v1/todos return valid hub wire payloads.
        let access = HubAccess(clientID: "e2e-client", clientSecret: "e2e-secret")
        for path in ["api/v1/sessions", "api/v1/todos"] {
            var req = URLRequest(url: baseURL.appendingPathComponent(path))
            req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
            CloudflareAccess.apply(access, to: &req, hub: baseURL)
            let (data, http) = try await Self.sendHTTP(req)
            #expect(http.statusCode == 200, "expected 200 for /\(path), got \(http.statusCode)")
            #expect(!CloudflareAccess.blocked(http, body: data))
            let decoded = try JSON.decoder.decode(JSONValue.self, from: data)
            if path.hasSuffix("sessions") {
                #expect((decoded["sessions"]?.array?.isEmpty) == false)
            } else {
                #expect((decoded["todos"]?.array?.isEmpty) == false)
            }
        }
    }

    private static func sendHTTP(_ request: URLRequest) async throws -> (Data, HTTPURLResponse) {
        #if os(Linux)
        return try sendLoopbackPOSIX(request)
        #else
        let session = URLSession(configuration: .ephemeral)
        defer { session.finishTasksAndInvalidate() }
        let (data, response) = try await session.data(for: request)
        guard let http = response as? HTTPURLResponse else {
            throw URLError(.badServerResponse)
        }
        return (data, http)
        #endif
    }

    #if os(Linux)
    /// Direct POSIX TCP HTTP/1.1 loopback client so Linux E2E tests do not depend on host libcurl
    /// versions supporting `CURLINFO_CAINFO` (libcurl >= 7.84).
    private static func sendLoopbackPOSIX(_ request: URLRequest) throws -> (Data, HTTPURLResponse) {
        guard let url = request.url, let port = url.port, port > 0, port <= Int(UInt16.max) else {
            throw URLError(.badURL)
        }
        let fd = Glibc.socket(AF_INET, Int32(SOCK_STREAM.rawValue), 0)
        guard fd >= 0 else { throw URLError(.cannotConnectToHost) }
        defer { Glibc.close(fd) }

        var addr = sockaddr_in()
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = UInt16(port).bigEndian
        addr.sin_addr.s_addr = UInt32(0x7F000001).bigEndian // 127.0.0.1
        let connected = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                Glibc.connect(fd, sa, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        guard connected == 0 else { throw URLError(.cannotConnectToHost) }

        let method = request.httpMethod ?? "GET"
        var target = url.path.isEmpty ? "/" : url.path
        if let query = url.query, !query.isEmpty { target += "?\(query)" }
        let body = request.httpBody ?? Data()
        var head = "\(method) \(target) HTTP/1.1\r\nHost: 127.0.0.1:\(port)\r\nConnection: close\r\n"
        for (name, value) in request.allHTTPHeaderFields ?? [:] {
            head += "\(name): \(value)\r\n"
        }
        if !body.isEmpty {
            head += "Content-Length: \(body.count)\r\n"
        }
        head += "\r\n"
        var payload = Data(head.utf8)
        payload.append(body)

        try payload.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return }
            var sent = 0
            while sent < payload.count {
                let n = Glibc.send(fd, base.advanced(by: sent), payload.count - sent, 0)
                guard n > 0 else { throw URLError(.networkConnectionLost) }
                sent += n
            }
        }

        var responseData = Data()
        var buf = [UInt8](repeating: 0, count: 16_384)
        while true {
            let n = Glibc.recv(fd, &buf, buf.count, 0)
            if n > 0 {
                responseData.append(contentsOf: buf[0..<n])
            } else if n == 0 {
                break
            } else if errno == EINTR {
                continue
            } else {
                throw URLError(.networkConnectionLost)
            }
        }

        let sep = Data("\r\n\r\n".utf8)
        guard let split = responseData.range(of: sep) else { throw URLError(.badServerResponse) }
        let headerText = String(decoding: responseData[..<split.lowerBound], as: UTF8.self)
        let lines = headerText.components(separatedBy: "\r\n")
        guard let statusLine = lines.first else { throw URLError(.badServerResponse) }
        let parts = statusLine.split(separator: " ", maxSplits: 2)
        guard parts.count >= 2, let statusCode = Int(parts[1]) else { throw URLError(.badServerResponse) }
        var headers: [String: String] = [:]
        for line in lines.dropFirst() {
            if let colon = line.firstIndex(of: ":") {
                let k = String(line[..<colon]).trimmingCharacters(in: .whitespaces)
                let v = String(line[line.index(after: colon)...]).trimmingCharacters(in: .whitespaces)
                headers[k] = v
            }
        }
        let bodyData = Data(responseData[split.upperBound...])
        guard let http = HTTPURLResponse(url: url, statusCode: statusCode, httpVersion: "HTTP/1.1", headerFields: headers) else {
            throw URLError(.badServerResponse)
        }
        return (bodyData, http)
    }
    #endif
}
