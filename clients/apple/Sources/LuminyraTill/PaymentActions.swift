import Foundation

extension Till {
    public enum PaymentAction: Sendable {
        case paymentIntent(clientSecret: String)
        case checkout(URL)
        case redirect(URL)
        case qrCode(String)
        case alipayApp(order: String)
        case wechatApp(WeChatAppParams)
        case wechatJSAPI(WeChatJSAPIParams)
        case wechatMiniProgram(WeChatJSAPIParams)
    }

    public enum PaymentError: Error {
        case timeout, invalidAction, invalidAccount, unverifiedTransaction
    }
}

private func required(_ value: String?) throws -> String {
    guard let value, !value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
        throw Till.PaymentError.invalidAction
    }
    return value
}

private func paymentURL(_ value: String?) throws -> URL {
    guard let url = URL(string: try required(value)), url.scheme == "https",
          let host = url.host, !host.isEmpty, url.user == nil, url.password == nil else {
        throw Till.PaymentError.invalidAction
    }
    return url
}

extension Till.Payment {
    public var isTerminal: Bool { status == .succeeded || status == .canceled }

    /// Interprets provider data only. The app decides whether to open a URL or start a native SDK.
    public func nextAction() throws -> Till.PaymentAction? {
        // A pending payment has not reached its provider. An unknown status is newer than this client: keep polling.
        guard status == .requiresPayment || status == .requiresAction else { return nil }
        switch flow {
        case .paymentIntent: return .paymentIntent(clientSecret: try required(clientSecret))
        case .checkout: return .checkout(try paymentURL(checkoutUrl))
        case .alipayPage, .alipayWap, .wechatH5: return .redirect(try paymentURL(redirectUrl))
        case .wechatNative: return .qrCode(try required(codeUrl))
        case .alipayApp: return .alipayApp(order: try required(orderString))
        case .wechatApp:
            guard let wechatApp else { throw Till.PaymentError.invalidAction }
            for field in [wechatApp.appId, wechatApp.partnerId, wechatApp.prepayId, wechatApp.package,
                          wechatApp.nonceStr, wechatApp.timeStamp, wechatApp.sign] { _ = try required(field) }
            return .wechatApp(wechatApp)
        case .wechatJsapi, .wechatMiniProgram:
            guard let jsapi else { throw Till.PaymentError.invalidAction }
            for field in [jsapi.appId, jsapi.timeStamp, jsapi.nonceStr, jsapi.package,
                          jsapi.signType, jsapi.paySign] { _ = try required(field) }
            return flow == .wechatJsapi ? .wechatJSAPI(jsapi) : .wechatMiniProgram(jsapi)
        case .appStore: return nil
        default: throw Till.PaymentError.invalidAction
        }
    }
}

extension Till.Subscription {
    public func nextAction() throws -> Till.PaymentAction? {
        if let checkoutUrl, !checkoutUrl.isEmpty { return .checkout(try paymentURL(checkoutUrl)) }
        if let clientSecret, !clientSecret.isEmpty { return .paymentIntent(clientSecret: try required(clientSecret)) }
        return nil
    }
}

extension TillClient {
    /// Polls reads only. The timeout also cancels a pending transport request.
    public func waitForPayment(id: String, interval: Duration = .seconds(2),
                               timeout: Duration = .seconds(120)) async throws -> Till.Payment {
        guard interval > .zero, timeout > .zero else { throw Till.ClientError.invalidInput }
        return try await withThrowingTaskGroup(of: Till.Payment.self) { group in
            group.addTask {
                while true {
                    try Task.checkCancellation()
                    let payment = try await getPayment(.init(id: id))
                    guard payment.id == id else { throw Till.ClientError.invalidResponse }
                    if payment.isTerminal { return payment }
                    try await Task.sleep(for: interval)
                }
            }
            group.addTask {
                try await Task.sleep(for: timeout)
                throw Till.PaymentError.timeout
            }
            defer { group.cancelAll() }
            guard let result = try await group.next() else { throw CancellationError() }
            return result
        }
    }
}
