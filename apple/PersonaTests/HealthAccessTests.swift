import Foundation
import HealthKit
import os
import Testing
@testable import Persona

/// Serializes async test sections across suites that mutate the shared `phoneAuth.health.asked` UserDefaults key
/// (`HealthAccessTests`, `HealthSnapshotTests`).
@MainActor
enum HealthAccessTestLock {
    private static var locked = false
    private static var waiters: [CheckedContinuation<Void, Never>] = []

    static func withLock<T>(_ body: () async throws -> T) async rethrows -> T {
        if locked {
            await withCheckedContinuation { waiters.append($0) }
        }
        locked = true
        defer {
            if waiters.isEmpty {
                locked = false
            } else {
                let next = waiters.removeFirst()
                next.resume()
            }
        }
        return try await body()
    }
}

/// Whether the Health tools are offered to the hub. The "asked" flag lives in UserDefaults, which a reinstall or a
/// restore empties; HealthKit keeps its own answers. `cachedStatus()` reads only the cached UserDefaults flag so
/// `@MainActor` callers never block on synchronous HealthKit XPC; lost-flag recovery runs off `@MainActor` and posts
/// `.phoneAccessAnswered` when HealthKit confirms a previous prompt (2026-11-28 report; iOS 27.2 `healthd` stall fix).
@Suite(.serialized)
@MainActor
struct HealthAccessTests {
    private let askedKey = "phoneAuth.health.asked"

    /// Runs body with the flag removed, HealthKit's answer replaced, recovery latch reset and the Health source on,
    /// then puts all back.
    private func withLostFlag(healthKitAsked: Bool, _ body: () async -> Void) async {
        await withLostFlag(probe: { healthKitAsked }, body)
    }

    private func withLostFlag(probe: @escaping @Sendable () -> Bool, _ body: () async -> Void) async {
        await HealthAccessTestLock.withLock {
            let flag = UserDefaults.standard.object(forKey: askedKey)
            let savedAvailable = HealthAccess.isHealthDataAvailable
            let savedProbe = HealthAccess.askedByHealthKit
            let enabled = PhoneDataSource.health.isEnabled
            HealthAccess.resetRecoveryForTesting()
            UserDefaults.standard.removeObject(forKey: askedKey)
            HealthAccess.isHealthDataAvailable = nil
            HealthAccess.askedByHealthKit = probe
            PhoneDataSource.health.isEnabled = true
            defer {
                HealthAccess.resetRecoveryForTesting()
                if let flag { UserDefaults.standard.set(flag, forKey: askedKey) } else { UserDefaults.standard.removeObject(forKey: askedKey) }
                HealthAccess.isHealthDataAvailable = savedAvailable
                HealthAccess.askedByHealthKit = savedProbe
                PhoneDataSource.health.isEnabled = enabled
            }
            await body()
        }
    }

    @Test func disabledHealthNeverPromptsOrRuns() async {
        let result = await PhoneToolRegistry.call(name: "phone_health_write_sample", args: .object([:]), autonomous: true) { _ in
            Issue.record("disabled health requested confirmation")
            return false
        }
        #expect(result.isError)
    }

    @Test func healthKitsAnswerRestoresALostFlagAsync() async {
        guard HKHealthStore.isHealthDataAvailable() else { return } // no Health on this device: .unavailable
        await withLostFlag(healthKitAsked: true) {
            // Directly exercise async lost-flag recovery.
            let recovered = await HealthAccess.recoverLostFlag()
            #expect(recovered)
            #expect(HealthAccess.cachedStatus() == .granted)
            #expect(UserDefaults.standard.bool(forKey: askedKey), "the flag is remembered again")
            #expect(PhoneDataSource.health.isActive)
            let names = Set(PhoneToolRegistry.enabledSpecs(healthLoaded: true).map(\.name))
            #expect(!PhoneToolRegistry.enabledSpecs().contains { $0.name == "phone_health_summary" })
            #expect(names.contains("phone_health_summary"))
            #expect(names.contains("phone_workouts_recent"))
            #expect(names.contains("phone_device_info"))
        }
    }

    @Test func cachedStatusNeverBlocksMainActorWhenHealthKitStalls() async {
        guard HKHealthStore.isHealthDataAvailable() else { return }
        let gate = DispatchSemaphore(value: 0)
        let (startedStream, markStarted) = AsyncStream.makeStream(of: Void.self)
        let probeState = OSAllocatedUnfairLock(initialState: (offMain: false, calls: 0))

        await withLostFlag(probe: {
            probeState.withLock {
                $0.calls += 1
                $0.offMain = !Thread.isMainThread
            }
            markStarted.yield()
            gate.wait()
            return true
        }) {
            let (notifications, notify) = AsyncStream.makeStream(of: Void.self)
            let observer = NotificationCenter.default.addObserver(
                forName: .phoneAccessAnswered,
                object: nil,
                queue: nil
            ) { _ in
                notify.yield()
            }
            defer {
                gate.signal()
                markStarted.finish()
                notify.finish()
                NotificationCenter.default.removeObserver(observer)
            }

            // Must return immediately on @MainActor before `gate.signal()` unblocks the HealthKit probe.
            #expect(HealthAccess.cachedStatus() == .notDetermined)
            #expect(!UserDefaults.standard.bool(forKey: askedKey))

            var startedIter = startedStream.makeAsyncIterator()
            #expect(await startedIter.next() != nil, "recovery should start on a utility queue")
            #expect(probeState.withLock { $0.offMain }, "HealthKit probe must run off @MainActor")
            // Keep `@MainActor` unblocked while the utility-queue probe is still parked on `gate`.
            #expect(HealthAccess.cachedStatus() == .notDetermined)

            gate.signal()
            var iter = notifications.makeAsyncIterator()
            #expect(await iter.next() != nil)
            #expect(HealthAccess.cachedStatus() == .granted)
            #expect(PhoneDataSource.health.isActive)

            // Repeat checks while cached status stays un-flagged must not spam the probe again without reset.
            UserDefaults.standard.removeObject(forKey: askedKey)
            #expect(HealthAccess.cachedStatus() == .notDetermined)
            #expect(probeState.withLock { $0.calls == 1 })
        }
    }

    @Test func neverAskedStaysNotDeterminedAndUnoffered() async {
        guard HKHealthStore.isHealthDataAvailable() else { return }
        await withLostFlag(healthKitAsked: false) {
            #expect(HealthAccess.cachedStatus() == .notDetermined)
            let recovered = await HealthAccess.recoverLostFlag()
            #expect(!recovered)
            #expect(HealthAccess.cachedStatus() == .notDetermined)
            #expect(!UserDefaults.standard.bool(forKey: askedKey))
            #expect(!PhoneDataSource.health.isActive, "Health asks only from Settings: nothing to offer before it")
            #expect(!PhoneToolRegistry.enabledSpecs(healthLoaded: true).contains { $0.name == "phone_health_summary" })
            #expect(throws: ToolFailure.self) { try HealthAccess.requireAccess() }
        }
    }

    @Test func theFlagAloneStillGrants() async {
        guard HKHealthStore.isHealthDataAvailable() else { return }
        await withLostFlag(healthKitAsked: false) {
            UserDefaults.standard.set(true, forKey: askedKey)
            #expect(HealthAccess.cachedStatus() == .granted)
        }
    }

    @Test func theHealthSwitchStillDecides() async {
        guard HKHealthStore.isHealthDataAvailable() else { return }
        await withLostFlag(healthKitAsked: true) {
            #expect(await HealthAccess.recoverLostFlag())
            PhoneDataSource.health.isEnabled = false
            #expect(!PhoneToolRegistry.enabledSpecs(healthLoaded: true).contains { $0.name == "phone_health_summary" })
        }
    }

    /// A device without HealthKit (for instance an iPad where `isHealthDataAvailable()` is false) must report
    /// `.unavailable` (never `.notNeeded`, whose `isUsable` is true) and never announce Health/workout tools.
    @Test func unavailableDeviceNeverOffersHealthTools() async {
        await withLostFlag(healthKitAsked: true) {
            HealthAccess.isHealthDataAvailable = { false }
            UserDefaults.standard.set(true, forKey: askedKey)
            PhoneDataSource.health.isEnabled = true

            #expect(HealthAccess.cachedStatus() == .unavailable)
            #expect(!HealthAccess.cachedStatus().isUsable)
            #expect(!PhoneDataSource.health.offered(.unavailable))
            #expect(!PhoneDataSource.health.isActive)
            #expect(await HealthAccess.request() == .unavailable)
            #expect(!(await HealthAccess.recoverLostFlag()))
            #expect(throws: ToolFailure.self) { try HealthAccess.requireAccess() }

            let names = Set(PhoneToolRegistry.enabledSpecs(healthLoaded: true).map(\.name))
            #expect(!names.contains { $0.hasPrefix("phone_health_") || $0.hasPrefix("phone_workout") })
            #expect(names.contains("phone_device_info"))
        }
    }
}
