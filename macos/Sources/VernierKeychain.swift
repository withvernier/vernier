import Foundation
import Security

enum VernierKeychainError: Error, Equatable, LocalizedError, Sendable {
    case invalidInput
    case itemNotFound
    case duplicateItem
    case interactionNotAllowed
    case authFailed
    case userCancelled
    case unexpectedStatus(OSStatus)

    static func mapStatus(_ status: OSStatus) -> VernierKeychainError? {
        switch status {
        case errSecSuccess:
            return nil
        case errSecItemNotFound:
            return .itemNotFound
        case errSecDuplicateItem:
            return .duplicateItem
        case errSecInteractionNotAllowed:
            return .interactionNotAllowed
        case errSecAuthFailed:
            return .authFailed
        case errSecUserCanceled:
            return .userCancelled
        default:
            return .unexpectedStatus(status)
        }
    }

    var errorDescription: String? {
        switch self {
        case .invalidInput:
            return "Invalid Keychain input"
        case .itemNotFound:
            return "Keychain item not found"
        case .duplicateItem:
            return "Keychain item already exists"
        case .interactionNotAllowed:
            return "Keychain interaction is not allowed"
        case .authFailed:
            return "Keychain authentication failed"
        case .userCancelled:
            return "Keychain prompt was cancelled"
        case .unexpectedStatus(let status):
            if let message = SecCopyErrorMessageString(status, nil) as String? {
                return message
            }
            return "Keychain error (\(status))"
        }
    }
}

protocol VernierSecretStore: Sendable {
    func saveToken(_ token: String, for profileID: UUID) throws
    func loadToken(for profileID: UUID) throws -> String?
    func deleteToken(for profileID: UUID) throws
    func copyIdentity(persistentRef: Data) throws -> SecIdentity?
}

final class VernierKeychain: VernierSecretStore, @unchecked Sendable {
    static let shared = VernierKeychain()
    static let defaultService = "dev.vernier.desk.remote"

    let service: String

    init(service: String = defaultService) {
        self.service = service
    }

    static func accountName(for profileID: UUID) -> String {
        "profile:\(profileID.uuidString.lowercased())"
    }

    func saveToken(_ token: String, for profileID: UUID) throws {
        let trimmed = token.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, let data = trimmed.data(using: .utf8) else {
            throw VernierKeychainError.invalidInput
        }
        let account = Self.accountName(for: profileID)
        let addQuery: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
            kSecValueData as String: data,
        ]
        let status = SecItemAdd(addQuery as CFDictionary, nil)
        if status == errSecSuccess {
            return
        }
        if status == errSecDuplicateItem {
            let matchQuery: [String: Any] = [
                kSecClass as String: kSecClassGenericPassword,
                kSecAttrService as String: service,
                kSecAttrAccount as String: account,
            ]
            let updateAttributes: [String: Any] = [
                kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
                kSecValueData as String: data,
            ]
            let updateStatus = SecItemUpdate(matchQuery as CFDictionary, updateAttributes as CFDictionary)
            if let error = VernierKeychainError.mapStatus(updateStatus) {
                throw error
            }
            return
        }
        if let error = VernierKeychainError.mapStatus(status) {
            throw error
        }
    }

    func loadToken(for profileID: UUID) throws -> String? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: Self.accountName(for: profileID),
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecItemNotFound {
            return nil
        }
        if let error = VernierKeychainError.mapStatus(status) {
            throw error
        }
        guard let data = result as? Data, let token = String(data: data, encoding: .utf8) else {
            throw VernierKeychainError.invalidInput
        }
        return token
    }

    func deleteToken(for profileID: UUID) throws {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: Self.accountName(for: profileID),
        ]
        let status = SecItemDelete(query as CFDictionary)
        if status == errSecItemNotFound {
            return
        }
        if let error = VernierKeychainError.mapStatus(status) {
            throw error
        }
    }

    func copyIdentity(persistentRef: Data) throws -> SecIdentity? {
        guard !persistentRef.isEmpty else {
            throw VernierKeychainError.invalidInput
        }
        let query: [String: Any] = [
            kSecValuePersistentRef as String: persistentRef,
            kSecReturnRef as String: true,
        ]
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecItemNotFound {
            return nil
        }
        if let error = VernierKeychainError.mapStatus(status) {
            throw error
        }
        guard let ref = result, CFGetTypeID(ref) == SecIdentityGetTypeID() else {
            return nil
        }
        // CoreFoundation type ID verified immediately above.
        return (ref as! SecIdentity)
    }
}

final class InMemorySecretStore: VernierSecretStore, @unchecked Sendable {
    private let lock = NSLock()
    private var tokens: [UUID: String] = [:]
    private var identities: [Data: SecIdentity] = [:]

    func saveToken(_ token: String, for profileID: UUID) throws {
        let trimmed = token.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            throw VernierKeychainError.invalidInput
        }
        lock.lock()
        tokens[profileID] = trimmed
        lock.unlock()
    }

    func loadToken(for profileID: UUID) throws -> String? {
        lock.lock()
        defer { lock.unlock() }
        return tokens[profileID]
    }

    func deleteToken(for profileID: UUID) throws {
        lock.lock()
        tokens.removeValue(forKey: profileID)
        lock.unlock()
    }

    func setIdentity(_ identity: SecIdentity, for persistentRef: Data) {
        lock.lock()
        identities[persistentRef] = identity
        lock.unlock()
    }

    func copyIdentity(persistentRef: Data) throws -> SecIdentity? {
        guard !persistentRef.isEmpty else {
            throw VernierKeychainError.invalidInput
        }
        lock.lock()
        defer { lock.unlock() }
        return identities[persistentRef]
    }
}
