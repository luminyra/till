import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
import Testing
import LuminyraTill

private let base = URL(string: "https://gateway.test/api/")!

@Test func requestBinding() async throws {
    let client = try TillClient(baseURL: base, accessToken: { "user" }, transport: { request in
        #expect(request.httpMethod == "POST")
        #expect(request.url?.absoluteString == base.absoluteString + "v1/payments")
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer user")
        let sent = try #require(request.httpBody)
        let object = try JSONSerialization.jsonObject(with: sent) as? NSDictionary
        let expected = try JSONSerialization.jsonObject(with: Data(#"{"purpose":"PURPOSE_TOP_UP","idempotencyKey":"retry"}"#.utf8)) as? NSDictionary
        #expect(object == expected)
        return (Data(#"{}"#.utf8), HTTPURLResponse(url: base, statusCode: 200, httpVersion: nil, headerFields: nil)!)
    })
    _ = try await client.createPayment(.init(purpose: .topUp, idempotencyKey: "retry"))
}

@Test func rejectsUnsafeCredentials() async throws {
    #expect(throws: Till.ClientError.self) {
        _ = try TillClient(baseURL: URL(string: "http://example.test/")!, accessToken: { nil })
    }
    for token in ["", "sk_x", "till_sk_x", "ward_sk_x", "parley_sk_x", "berth_enroll_x", "my-app_enroll_x", "Bearer bad", "x\r\ny"] {
        let client = try TillClient(baseURL: base, accessToken: { token }, transport: { _ in
            Issue.record("Unexpected network call")
            throw CancellationError()
        })
        await #expect(throws: Till.ClientError.self) {
            _ = try await client.createPayment(.init(purpose: .topUp, idempotencyKey: "retry"))
        }
    }
}

@Test func errorDetails() async throws {
    let client = try TillClient(baseURL: base, accessToken: { "user" }, transport: { _ in
        let response = HTTPURLResponse(url: base, statusCode: 429, httpVersion: nil, headerFields: ["Retry-After": "7"])!
        return (Data(#"{"details":[{"reason":"RATE_LIMITED"}]}"#.utf8), response)
    })
    do {
        _ = try await client.createPayment(.init(purpose: .topUp, idempotencyKey: "retry"))
        Issue.record("Expected HTTP error")
    } catch let error as Till.HTTPError {
        #expect(error.code == "RATE_LIMITED")
        #expect(error.status == 429)
        #expect(error.retryAfter == "7")
    }
}

@Test func rejectsInvalidRetryKeys() async throws {
    let client = try TillClient(baseURL: base, accessToken: { "user" }, transport: { _ in
        Issue.record("Unexpected network call")
        throw CancellationError()
    })
    for key in ["", "  ", "a b", "x?", "字", String(repeating: "a", count: 129), "bad\nkey"] {
        await #expect(throws: Till.ClientError.self) {
            _ = try await client.createPayment(.init(idempotencyKey: key))
        }
        await #expect(throws: Till.ClientError.self) {
            _ = try await client.createSubscription(.init(idempotencyKey: key))
        }
        await #expect(throws: Till.ClientError.self) {
            _ = try await client.changeSubscription(.init(id: "s", idempotencyKey: key))
        }
    }
}

@Test func changeSubscriptionPreservesKey() async throws {
    let client = try TillClient(baseURL: base, accessToken: { "user" }, transport: { request in
        #expect(request.url?.absoluteString == base.absoluteString + "v1/subscriptions/s:change")
        let sent = try #require(request.httpBody)
        let body = try JSONDecoder().decode([String: String].self, from: sent)
        #expect(body == ["planId": "p", "idempotencyKey": "k"])
        return (Data("{}".utf8), HTTPURLResponse(url: base, statusCode: 200, httpVersion: nil, headerFields: nil)!)
    })
    _ = try await client.changeSubscription(.init(id: "s", planId: "p", idempotencyKey: "k"))
}

@Test func acceptsMaxLengthKey() async throws {
    let key = String(repeating: "a", count: 119) + "._:@/+=-9"
    let client = try TillClient(baseURL: base, accessToken: { "user" }, transport: { _ in
        return (Data("{}".utf8), HTTPURLResponse(url: base, statusCode: 200, httpVersion: nil, headerFields: nil)!)
    })
    _ = try await client.createSubscription(.init(idempotencyKey: key))
}

@Test func paymentActionValidation() throws {
    var payment = Till.Payment(flow: .checkout, status: .requiresAction, checkoutUrl: "https://pay.example/checkout")
    guard case .checkout(let url) = try payment.nextAction() else { Issue.record("Expected checkout"); return }
    #expect(url.host == "pay.example")
    for unsafe in ["javascript:alert(1)", "http://pay.test/", "https://x@y.com/"] {
        payment.checkoutUrl = unsafe
        #expect(throws: Till.PaymentError.self) { try payment.nextAction() }
    }
    payment.flow = .wechatNative
    payment.codeUrl = "weixin://wxpay/qr"
    guard case .qrCode(let code) = try payment.nextAction() else { Issue.record("Expected QR"); return }
    #expect(code == payment.codeUrl)
    payment.flow = .wechatApp
    #expect(throws: Till.PaymentError.self) { try payment.nextAction() }
    payment.status = .canceled
    #expect(payment.isTerminal)
    #expect(try payment.nextAction() == nil)
    payment.status = .processing
    #expect(!payment.isTerminal)
    #expect(try payment.nextAction() == nil)
}

private actor Calls {
    var count = 0
    func increment() -> Int { count += 1; return count }
}

@Test func waitPollsOnlyReadsAndEnforcesTimeout() async throws {
    let log = Calls()
    let client = try TillClient(baseURL: base, accessToken: { "user" }, transport: { request in
        #expect(request.httpMethod == "GET")
        let status: Till.PaymentStatus = await log.increment() == 2 ? .succeeded : .processing
        let payment = Till.Payment(id: "42", status: status)
        return (try JSONEncoder().encode(payment), HTTPURLResponse(url: base, statusCode: 200, httpVersion: nil, headerFields: nil)!)
    })
    let payment = try await client.waitForPayment(id: "42", interval: .milliseconds(1), timeout: .seconds(2))
    #expect(payment.status == .succeeded)
    #expect(await log.count == 2)
    await #expect(throws: Till.PaymentError.self) {
        try await client.waitForPayment(id: "42", timeout: .milliseconds(10))
    }
}

@Test func verifiedTransactionNeedsBackendConfirmation() async throws {
    let token = UUID()
    let account = Till.AppStoreAccount(appAccountToken: token.uuidString,
                                       products: [.init(productId: "pack")], environment: .sandbox)
    #expect(try account.purchaseToken(productId: "pack", environment: .sandbox) == token)
    #expect(throws: Till.PaymentError.self) { try account.purchaseToken(productId: "pack", environment: .production) }
    #expect(throws: Till.PaymentError.self) { try account.purchaseToken(productId: "other", environment: .sandbox) }
    let log = Calls()
    let client = try TillClient(baseURL: base, accessToken: { "user" }, transport: { request in
        let transaction = try JSONDecoder().decode(Till.SubmitAppStoreTransactionRequest.self, from: request.httpBody!)
        let result = transaction.signedTransaction == "good" ? #"{"payment":{"status":"PAYMENT_STATUS_SUCCEEDED"}}"# : "{}"
        return (Data(result.utf8), HTTPURLResponse(url: base, statusCode: 200, httpVersion: nil, headerFields: nil)!)
    })
    await #expect(throws: Till.ClientError.self) {
        try await client.submitVerifiedTransaction(jws: "unconfirmed") { _ = await log.increment() }
    }
    #expect(await log.count == 0)
    try await client.submitVerifiedTransaction(jws: "good") { _ = await log.increment() }
    #expect(await log.count == 1)
}

@Test func appStoreRejectsAnExistingExternalSubscription() throws {
    let token = UUID()
    let account = Till.AppStoreAccount(appAccountToken: token.uuidString,
        products: [.init(productId: "monthly", planId: "plan")], openSubscriptionId: "open", environment: .sandbox)
    #expect(throws: Till.PaymentError.self) {
        try account.purchaseToken(productId: "monthly", environment: .sandbox)
    }
    #expect(throws: Till.PaymentError.self) {
        try account.purchaseToken(productId: "monthly", environment: .sandbox,
                                  openSubscription: .init(id: "open", provider: .stripe))
    }
    #expect(try account.purchaseToken(productId: "monthly", environment: .sandbox,
                                     openSubscription: .init(id: "open", provider: .appStore)) == token)
}

@Test func newerServerValuesNeitherFailNorGetLost() async throws {
    let json = #"{"id":"1","provider":"PROVIDER_NEW","status":"PAYMENT_STATUS_NEW","flow":"FLOW_NEW","amount":"5","added":{"x":1}}"#
    let client = try TillClient(baseURL: base, accessToken: { "user" }, transport: { _ in
        (Data(json.utf8), HTTPURLResponse(url: base, statusCode: 200, httpVersion: nil, headerFields: nil)!)
    })
    let payment = try await client.getPayment(.init(id: "1"))
    #expect(payment.provider == .unknown("PROVIDER_NEW"))
    #expect(payment.status?.rawValue == "PAYMENT_STATUS_NEW")
    #expect(payment.amount == "5")
    #expect(!payment.isTerminal)
    #expect(try payment.nextAction() == nil)
    let saved = try JSONSerialization.jsonObject(with: JSONEncoder().encode(payment)) as? [String: Any]
    #expect(saved?["provider"] as? String == "PROVIDER_NEW")
    #expect(try JSONDecoder().decode(Till.Payment.self, from: Data(#"{"provider":"PROVIDER_STRIPE"}"#.utf8)).provider == .stripe)
}
