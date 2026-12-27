import Foundation
import CryptoKit
import Security
import Darwin

final class FixtureKey {
    let key: SecureEnclave.P256.Signing.PrivateKey
    init() throws {
        guard SecureEnclave.isAvailable else { throw NSError(domain: "fixture", code: 1) }
        var err: Unmanaged<CFError>?
        guard let ac = SecAccessControlCreateWithFlags(nil, kSecAttrAccessibleWhenUnlockedThisDeviceOnly, [.privateKeyUsage], &err) else {
            throw NSError(domain: "fixture", code: 2)
        }
        // Opaque CryptoKit typed key only; never access dataRepresentation,
        // no private export, no Keychain item insertion.
        key = try SecureEnclave.P256.Signing.PrivateKey(accessControl: ac)
    }
}
@_cdecl("fixture_swift_key_create")
public func fixtureSwiftCreate() -> UnsafeMutableRawPointer? {
    guard let k = try? FixtureKey() else { return nil }
    return Unmanaged.passRetained(k).toOpaque()
}
@_cdecl("fixture_swift_key_release")
public func fixtureSwiftRelease(_ p: UnsafeMutableRawPointer?) {
    if let p { Unmanaged<FixtureKey>.fromOpaque(p).release() }
}
private func copyPublic(_ d: Data,_ n: UnsafeMutablePointer<Int>?) -> UnsafeMutablePointer<UInt8>? {
    guard let n, !d.isEmpty, let p = malloc(d.count) else { return nil }
    d.copyBytes(to: p.assumingMemoryBound(to: UInt8.self), count: d.count)
    n.pointee = d.count
    return p.assumingMemoryBound(to: UInt8.self)
}
@_cdecl("fixture_swift_public")
public func fixtureSwiftPublic(_ p: UnsafeMutableRawPointer?,_ n: UnsafeMutablePointer<Int>?) -> UnsafeMutablePointer<UInt8>? {
    guard let p else { return nil }
    let key = Unmanaged<FixtureKey>.fromOpaque(p).takeUnretainedValue().key
    return copyPublic(key.publicKey.x963Representation,n)
}
// Internal same-process C ABI only; no CLI/API exposes a sign operation.
// Go calls this only after exact owner challenge + original tuple validation.
@_cdecl("fixture_swift_sign_challenge")
public func fixtureSwiftSign(_ p: UnsafeMutableRawPointer?,_ b: UnsafePointer<UInt8>?,_ count: Int,_ n: UnsafeMutablePointer<Int>?) -> UnsafeMutablePointer<UInt8>? {
    guard let p, let b, count > 0, count <= 4096 else { return nil }
    let key = Unmanaged<FixtureKey>.fromOpaque(p).takeUnretainedValue().key
    let data = Data(bytes:b,count:count)
    guard let signature = try? key.signature(for:data) else { return nil }
    return copyPublic(signature.derRepresentation,n)
}
