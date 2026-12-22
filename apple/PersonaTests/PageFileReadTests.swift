import Foundation
import Testing
@testable import Persona

/// The computer answers a read confined to `within` (`file/download`), or refuses it with 409 `node_outdated` when its
/// Persona cannot confine it ("old*" paths here); every request is kept to check what was asked.
private final class PageFileProtocol: URLProtocol, @unchecked Sendable {
    private static let lock = NSLock()
    nonisolated(unsafe) private static var seen: [URLComponents] = []
    static func reset() { lock.withLock { seen = [] } }
    static var requests: [URLComponents] { lock.withLock { seen } }
    override class func canInit(with request: URLRequest) -> Bool { request.url?.host == "pagefile.invalid" }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        let parts = URLComponents(url: request.url!, resolvingAgainstBaseURL: false)!
        Self.lock.withLock { Self.seen.append(parts) }
        let path = parts.queryItems?.first { $0.name == "path" }?.value ?? ""
        let confined = parts.queryItems?.contains { $0.name == "within" } == true
        var status = 200
        var body = Data(path.utf8)
        if path.hasPrefix("old"), confined {
            status = 409
            body = Data(#"{"error":"needs a redeploy","code":"node_outdated"}"#.utf8)
        } else if path.hasPrefix("gone") {
            status = 404
            body = Data(#"{"error":"not found","code":"not_found"}"#.utf8)
        }
        let response = HTTPURLResponse(url: request.url!, statusCode: status, httpVersion: "HTTP/1.1",
                                       headerFields: ["Content-Type": status == 200 ? "text/css" : "application/json",
                                                      "Content-Length": String(body.count)])!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: body)
        client?.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}

@Suite(.serialized)
struct PageFileReadTests {
    private func api() -> APIClient {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [PageFileProtocol.self]
        return APIClient(config: ServerConfig(url: URL(string: "https://pagefile.invalid")!, token: "fixture-token"),
                         session: URLSession(configuration: configuration))
    }

    private func within(_ parts: URLComponents) -> [String] {
        parts.queryItems?.filter { $0.name == "within" }.compactMap(\.value) ?? []
    }

    @Test func aConfinedReadSendsItsFolders() async throws {
        PageFileProtocol.reset()
        let data = try await api().pageFileBytes(machine: "m1", path: "new.css", cwd: nil, within: ["/w/site", "/w"], maxBytes: 1 << 20)
        #expect(String(decoding: data, as: UTF8.self) == "new.css")
        #expect(PageFileProtocol.requests.map(within) == [["/w/site", "/w"]])
    }

    /// On purpose: a computer that cannot confine the read is read as before, once more without `within`.
    @Test func aComputerThatCannotConfineIsReadAgainWithoutWithin() async throws {
        PageFileProtocol.reset()
        let data = try await api().pageFileBytes(machine: "m1", path: "old.css", cwd: nil, within: ["/w/site"], maxBytes: 1 << 20)
        #expect(String(decoding: data, as: UTF8.self) == "old.css")
        #expect(PageFileProtocol.requests.map(within) == [["/w/site"], []])
    }

    @Test func otherFailuresAreNotRetried() async {
        PageFileProtocol.reset()
        await #expect(throws: APIError.self) {
            _ = try await api().pageFileBytes(machine: "m1", path: "gone.css", cwd: nil, within: ["/w/site"], maxBytes: 1 << 20)
        }
        #expect(PageFileProtocol.requests.count == 1)
    }
}
