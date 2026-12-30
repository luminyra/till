# LuminyraTill

Swift 6.2 用户端 SDK，支持 iOS 16、Mac Catalyst 16 和 macOS 13 起的系统。提供付款、退款查询、余额、订阅、发票和 App Store 交易能力，运行时仅依赖系统框架。

## Swift Package Manager

在应用的 `Package.swift` 中引用相邻仓库，再把产品加入应用目标的依赖列表。

```swift
// Package.dependencies
.package(path: "../till")

// Target.dependencies
.product(name: "LuminyraTill", package: "till")
```

远程集成使用仓库根地址 `https://github.com/luminyra/till.git`，选择已包含此客户端的提交或标签。

## 使用

```swift
import Foundation
import LuminyraTill

func example(baseURL: URL, token: @escaping Till.AccessToken) async throws {
    let client = try TillClient(baseURL: baseURL, accessToken: token)
    let result = try await client.listPayments(.init(pageSize: 20))
    // 在应用中使用 result
    _ = result
}
```

`createPayment`、`createSubscription`、`changeSubscription` 必须传 `idempotencyKey`，长度为 1–128，仅可使用英文字母、数字和 `._:@/+=-`。同一业务操作重试时复用原值。查询下一页时将上次响应的 `nextPageToken` 原样放入 `pageToken`。

`baseURL` 使用可信 HTTPS 地址，允许路径前缀，只有回环地址允许 HTTP。`accessToken` 在需要认证时读取当前用户的原始访问令牌，不含 `Bearer ` 前缀。不要在应用中嵌入服务密钥。默认传输使用 `URLSession` 并拒绝重定向。测试可注入 `transport`，自定义传输也需拒绝重定向。请求超过 30 秒没有收到数据会超时，长轮询另加等待时间。

`Till.ClientError` 表示客户端校验或响应格式错误。`Till.HTTPError` 提供 `status`、`code`、`message`、原始 `details` 和 `retryAfter`。网络错误、取消和解码错误原样抛出。请避免记录完整响应内容。

所有方法见 [API.swift](Sources/LuminyraTill/API.swift)。

## 维护接口

[`sdk/contract/rpc.json`](../../sdk/contract/rpc.json) 是各端共用的用户接口清单。生成器依据 `api/proto` 的 HTTP 绑定和消息定义生成 Swift 方法、请求和响应类型。按 protobuf JSON 约定，64 位整数使用十进制字符串，时间戳使用 RFC 3339 字符串，字节使用 Base64 字符串。服务端新增的枚举值解码为 `.unknown(原始值)`，`switch` 需处理该分支。

三端共用[同一个生成器](../typescript/tool/generate.mjs)。使用 Node.js 在仓库根目录执行以下操作，应用构建无须 Node.js。

```sh
cd sdk/typescript
npm ci
npm run generate
```

在 Luminyra 工作区中，从本仓库根目录通过 `tug dev run -only till -- swift test -j 2` 验证，远端需已配置 Swift 6.2。测试使用模拟传输，不访问真实用户数据。

## 支付动作与结果

```swift
if let action = try payment.nextAction() {
    try await presentPayment(action)
}
let result = try await client.waitForPayment(id: paymentId)
if result.status == .succeeded {
    // 刷新服务端权益
}
```

应用实现 `presentPayment`，按 `Till.PaymentAction` 选择 PaymentIntent、Checkout、HTTPS 跳转、二维码、支付宝 App、微信 App、JSAPI 或小程序。缺少必要参数时抛出 `invalidAction`。应用负责校验支付域名并调用渠道 SDK。`Subscription.nextAction()` 支持 Checkout 和 PaymentIntent。支付已处理完、正在处理或走 App Store 时没有前端动作。

`waitForPayment` 只轮询查询接口，默认每 2 秒一次，120 秒超时，收到 `succeeded` 或 `canceled` 即返回。超时抛出 `Till.PaymentError.timeout`，网络错误直接抛出。此时可重新查询原支付，勿重复创建订单。

## StoreKit 2

在能导入 StoreKit 的系统中，用 `getAppStoreAccount` 获取账户和商品，再使用已验证的 `AppTransaction` 环境。若已有未结束的订阅，购买套餐前须传入该订阅，只有 ID 匹配且由 App Store 计费才允许继续。

```swift
let option = try account.purchaseOption(for: product, environment: appTransaction.environment,
                                        openSubscription: existingSubscription)
if case .success(let receipt) = try await product.purchase(options: [option]) {
    try await client.submitStoreKit(receipt)
}
```

同样处理 `Transaction.updates` 和 `Transaction.unfinished`。适配器仅接受已验证的交易，提交 JWS 并收到服务端确认后才执行 `finish()`。已有交易观察器可用 `purchaseToken` 和 `submitVerifiedTransaction(jws:finish:)` 接入。无 StoreKit 的环境只提供后两者。
