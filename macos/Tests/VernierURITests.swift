import Foundation

@testable import VernierShell

@main
struct VernierURITests {
    static func main() throws {
        let path = try XCTUnwrap(CommandLine.arguments.dropFirst().first, "expected shared vector file path")
        let data = try Data(contentsOf: URL(fileURLWithPath: path))
        let vectors = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [[String: Any]])
        try XCTAssertFalse(vectors.isEmpty, "shared vector file must contain cases")
        let harness = TestHarness()
        for vector in vectors {
            let name = try XCTUnwrap(vector["name"] as? String)
            harness.run("VernierURI / \(name)") { try runVector(vector) }
        }
        harness.run("VernierURI / byte limits") {
            let prefix = "vernier://self/-/files/"
            let limit = prefix + String(repeating: "a", count: VernierURI.maxURIBytes - prefix.utf8.count)
            try checkBytes(try VernierURI.display(VernierURI.parse(limit)), limit, "URI at limit")
            _ = try checkCode("invalid_uri") { try VernierURI.parse(limit + "a") }
        }
        harness.run("VernierURI / UTF-8 identity") {
            let composed = try VernierURI.parse("vernier://self/-/files/%C3%A9")
            let decomposed = try VernierURI.parse("vernier://self/-/files/e%CC%81")
            try XCTAssertFalse(composed.objectID == decomposed.objectID, "file keys are byte-sensitive")
            try checkBytes(try VernierURI.display(decomposed), "vernier://self/-/files/e%CC%81", "Display")
            let bom = "vernier://self/-/files/%EF%BB%BF"
            try checkBytes(try VernierURI.display(VernierURI.parse(bom)), bom, "UTF-8 BOM within a segment")
            _ = try checkCode("invalid_uri") { try VernierURI.parse("vernier://self/-/files/a%3A%CC%81") }
            _ = try checkCode("invalid_uri") { try VernierURI.parse("vernier://self/-/files/%ED%A0%80") }
        }
        exit(harness.finish())
    }

    private static func runVector(_ vector: [String: Any]) throws {
        let input = try XCTUnwrap(vector["input"] as? String)
        let stage = try XCTUnwrap(vector["stage"] as? String)
        let code = vector["code"] as? String
        switch stage {
        case "parse":
            try runResourceVector(vector, input: input, code: code)
        case "action":
            if let action = try checkCode(code, { try VernierURI.parseAction(input) }) {
                try checkPayload(action, vector["action"], "action")
            }
        case "legacy":
            if let alias = try checkCode(code, { try VernierURI.parseLegacy(input) }) {
                try checkPayload(alias, vector["alias"], "alias")
            }
        case "resolve", "read":
            // These fixtures exercise downstream policy, so the shell checks their syntax.
            _ = try VernierURI.parse(input)
        default:
            throw TestFailure(message: "unknown vector stage \(stage)")
        }
    }

    private static func runResourceVector(_ vector: [String: Any], input: String, code: String?) throws {
        guard let parsed = try checkCode(code, { try VernierURI.parse(input) }) else { return }
        try checkPayload(parsed, vector["parsed"], "parsed")
        try checkBytes(try VernierURI.display(parsed), try XCTUnwrap(vector["display"] as? String), "Display")

        guard let refObject = vector["ref"] else { return }
        let ref = try JSONDecoder().decode(VernierURI.ResourceRef.self, from: JSONSerialization.data(withJSONObject: refObject))
        let canonical = try VernierURI.canonical(ref)
        try checkBytes(canonical, try XCTUnwrap(vector["canonical"] as? String), "Canonical")
        let pinned = try checkCode(vector["pin_code"] as? String) { try VernierURI.pinned(ref) }
        try checkBytes(pinned, vector["pinned"] as? String, "Pinned")

        for form in [canonical, pinned].compactMap({ $0 }) {
            let roundTrip = try VernierURI.parse(form)
            try XCTAssertEqual(roundTrip.kind, parsed.kind, "round-trip kind")
            try XCTAssertEqual(roundTrip.objectID, parsed.objectID, "round-trip object ID")
            try XCTAssertEqual(roundTrip.revision, ref.revision, "round-trip revision")
        }
    }

    private static func checkCode<T>(_ expected: String?, _ operation: () throws -> T) throws -> T? {
        let result: T
        do {
            result = try operation()
        } catch let code as VernierURI.Code {
            try XCTAssertEqual(code.rawValue, expected, "URI error")
            return nil
        }
        try XCTAssertNil(expected, "expected a URI error")
        return result
    }

    private static func checkPayload<T: Encodable>(_ value: T, _ expected: Any?, _ label: String) throws {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        let actual = try JSONSerialization.jsonObject(with: encoder.encode(value))
        let actualBytes = try JSONSerialization.data(withJSONObject: actual, options: .sortedKeys)
        let expectedBytes = try JSONSerialization.data(withJSONObject: XCTUnwrap(expected), options: .sortedKeys)
        // Keep OAuth callback values out of failure messages.
        try XCTAssertTrue(actualBytes == expectedBytes, "\(label) differs from the shared vector")
    }

    private static func checkBytes(_ actual: String?, _ expected: String?, _ label: String) throws {
        try XCTAssertEqual(actual.map { Data($0.utf8) }, expected.map { Data($0.utf8) }, label)
    }
}
