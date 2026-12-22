import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
#if canImport(Glibc)
import Glibc
#endif
import PersonaNavigationSchedules
import Testing

/// Live end-to-end test exercising `NavigationClient` and `NavigationStore` over real HTTP
/// against `scripts/mock/mock_hub.py` when `PERSONA_E2E_HUB_URL` is provided.
@Suite struct NavigationHubE2ETests {
    @Test func navigationStoreRoundTripsAgainstLiveMockHub() async throws {
        let env = ProcessInfo.processInfo.environment
        let required = env["PERSONA_E2E_HUB_REQUIRED"] == "1"
        guard let rawBase = env["PERSONA_E2E_HUB_URL"], !rawBase.isEmpty else {
            #expect(!required, "PERSONA_E2E_HUB_REQUIRED=1 requires PERSONA_E2E_HUB_URL to be set")
            return
        }
        let baseURL = try #require(URL(string: rawBase))
        let token = env["PERSONA_E2E_HUB_TOKEN"] ?? "mock"

        let client = NavigationClient { request in
            var urlRequest = URLRequest(url: baseURL.appendingPathComponent(String(request.path.dropFirst())))
            urlRequest.httpMethod = request.method.rawValue
            urlRequest.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
            if let body = request.body {
                urlRequest.httpBody = try JSONEncoder().encode(body)
                urlRequest.setValue("application/json", forHTTPHeaderField: "Content-Type")
            } else if let tabs = request.tabs {
                urlRequest.httpBody = try JSONEncoder().encode(tabs)
                urlRequest.setValue("application/json", forHTTPHeaderField: "Content-Type")
            } else if let sidebar = request.sidebar {
                urlRequest.httpBody = try JSONEncoder().encode(sidebar)
                urlRequest.setValue("application/json", forHTTPHeaderField: "Content-Type")
            }
            let (data, http) = try await Self.sendHTTP(urlRequest)
            return NavigationClient.Response(status: http.statusCode, body: data)
        }

        let inbox = NavigationPageID(rawValue: "inbox")
        let todos = NavigationPageID(rawValue: "todos")
        let routines = NavigationPageID(rawValue: "routines")

        let writer = NavigationStore(client: client)
        await writer.refresh()
        #expect(await writer.state.access == .editable)

        await writer.apply(.reorder([todos, inbox, routines]))
        await writer.apply(.setVisibility(routines, .hidden))
        await writer.save()
        let saved = await writer.state
        #expect(saved.hasDraft == false)
        #expect(saved.confirmedArrangement.order == [todos, inbox, routines])
        #expect(saved.confirmedArrangement.hidden.contains(routines))

        // Read back through a fresh store over real HTTP to confirm server-side persistence.
        let reader = NavigationStore(client: client)
        await reader.refresh()
        let reloaded = await reader.state
        #expect(reloaded.access == .editable)
        #expect(reloaded.confirmedArrangement.order == [todos, inbox, routines])
        #expect(reloaded.confirmedArrangement.hidden.contains(routines))
    }

    private static func sendHTTP(_ request: URLRequest) async throws -> (Data, HTTPURLResponse) {
        #if os(Linux)
        return try sendLoopbackPOSIX(request)
        #else
        let session = URLSession(configuration: .ephemeral)
        defer { session.finishTasksAndInvalidate() }
        let (data, response) = try await session.data(for: request)
        guard let http = response as? HTTPURLResponse else {
            throw NavigationFailure.invalidResponse
        }
        return (data, http)
        #endif
    }

    #if os(Linux)
    private static func sendLoopbackPOSIX(_ request: URLRequest) throws -> (Data, HTTPURLResponse) {
        guard let url = request.url, let port = url.port, port > 0, port <= Int(UInt16.max) else {
            throw NavigationFailure.transport
        }
        let fd = Glibc.socket(AF_INET, Int32(SOCK_STREAM.rawValue), 0)
        guard fd >= 0 else { throw NavigationFailure.transport }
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
        guard connected == 0 else { throw NavigationFailure.transport }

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
                guard n > 0 else { throw NavigationFailure.transport }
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
                throw NavigationFailure.transport
            }
        }

        let sep = Data("\r\n\r\n".utf8)
        guard let split = responseData.range(of: sep) else { throw NavigationFailure.invalidResponse }
        let headerText = String(decoding: responseData[..<split.lowerBound], as: UTF8.self)
        let lines = headerText.components(separatedBy: "\r\n")
        guard let statusLine = lines.first else { throw NavigationFailure.invalidResponse }
        let parts = statusLine.split(separator: " ", maxSplits: 2)
        guard parts.count >= 2, let statusCode = Int(parts[1]) else { throw NavigationFailure.invalidResponse }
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
            throw NavigationFailure.invalidResponse
        }
        return (bodyData, http)
    }
    #endif
}
