import Foundation

extension Till.AppStoreAccount {
    public func purchaseToken(productId: String, environment: Till.AppStoreEnvironment,
                              openSubscription: Till.Subscription? = nil) throws -> UUID {
        guard environment != .unspecified, self.environment == environment,
              !productId.isEmpty, let product = products?.first(where: { $0.productId == productId }),
              let value = appAccountToken, let token = UUID(uuidString: value) else {
            throw Till.PaymentError.invalidAccount
        }
        if product.planId?.isEmpty == false, let id = openSubscriptionId, !id.isEmpty {
            guard openSubscription?.id == id, openSubscription?.provider == .appStore else {
                throw Till.PaymentError.invalidAccount
            }
        }
        return token
    }
}

extension TillClient {
    /// Useful when a separate StoreKit observer already verified the transaction.
    @discardableResult
    public func submitVerifiedTransaction(jws: String, finish: @Sendable () async -> Void)
        async throws -> Till.SubmitAppStoreTransactionResponse {
        guard !jws.isEmpty else { throw Till.ClientError.invalidInput }
        let result = try await submitAppStoreTransaction(.init(signedTransaction: jws))
        guard result.payment?.status == .succeeded || result.subscription?.id?.isEmpty == false else {
            throw Till.ClientError.invalidResponse
        }
        await finish()
        return result
    }
}

#if canImport(StoreKit)
import StoreKit

extension Till.AppStoreAccount {
    public func purchaseOption(for product: Product, environment: AppStore.Environment,
                               openSubscription: Till.Subscription? = nil) throws -> Product.PurchaseOption {
        let target: Till.AppStoreEnvironment
        switch environment {
        case .production: target = .production
        case .sandbox: target = .sandbox
        default: throw Till.PaymentError.invalidAccount
        }
        return .appAccountToken(try purchaseToken(productId: product.id, environment: target,
                                                   openSubscription: openSubscription))
    }
}

extension TillClient {
    /// Use for purchase results, Transaction.updates and Transaction.unfinished.
    @discardableResult
    public func submitStoreKit(_ verification: VerificationResult<StoreKit.Transaction>)
        async throws -> Till.SubmitAppStoreTransactionResponse {
        guard case let .verified(transaction) = verification else { throw Till.PaymentError.unverifiedTransaction }
        return try await submitVerifiedTransaction(jws: verification.jwsRepresentation) {
            await transaction.finish()
        }
    }
}
#endif
