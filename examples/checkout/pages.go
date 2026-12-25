package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	ward "github.com/luminyra/ward/sdk"
)

//go:embed style.css
var style string

//go:embed pages.html
var source string

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{"money": money}).Parse(source))

// subscription is one with the page that pays it, while it waits for that.
type subscription struct {
	*paymentv1.Subscription
	Cashier string
}

// view is what a page shows.
type view struct {
	Title, Text, Link, Label string
	Me                       ward.Identity
	// Base is the shop's URL, and Zh whether the reader reads Chinese.
	Base string
	Zh   bool

	CanStripe, CanChina, CanApple bool
	Packs                         []*paymentv1.Pack
	Plans                         []*paymentv1.Plan
	Payments                      []*paymentv1.Payment
	Subscriptions                 []subscription

	Payment                   *paymentv1.Payment
	Cashier, ConsoleLink      string
	Open, Refresh, CanDispute bool
}

func (s *shop) render(w http.ResponseWriter, r *http.Request, status int, page string, v view) {
	v.Base, v.Zh = s.url, chinese(r.Header.Get("Accept-Language"))
	var b bytes.Buffer
	if err := pages.ExecuteTemplate(&b, page, v); err != nil {
		s.log.ErrorContext(r.Context(), "page not made", "page", page, "error", err)
		http.Error(w, "Something went wrong.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}

// chinese reports whether Chinese comes before English among the languages a
// browser asks for.
func chinese(accept string) bool {
	accept = strings.ToLower(accept)
	zh, en := strings.Index(accept, "zh"), strings.Index(accept, "en")
	return zh >= 0 && (en < 0 || zh < en)
}

// T is text in the reader's language: what is not in the list, such as
// till's own words, stays as it is.
func (v view) T(text string) string {
	if zh, ok := inChinese[text]; ok && v.Zh {
		return zh
	}
	return text
}

// Name is one of till's enums in words: PAYMENT_STATUS_SUCCEEDED is paid.
func (v view) Name(e fmt.Stringer) string { return v.T(names[e.String()]) }

// Credit is an amount of credit, which may be in points.
func (v view) Credit(p *paymentv1.Pack) string { return money(p.GetCredit(), p.GetCreditCurrency()) }

// money writes an amount: the shop's own currencies have two decimals, and
// credit of any other kind, such as points, is whole.
func money(amount int64, currency string) string {
	switch currency {
	case "CNY":
		return fmt.Sprintf("¥%d.%02d", amount/100, amount%100)
	case "USD":
		return fmt.Sprintf("$%d.%02d", amount/100, amount%100)
	}
	return fmt.Sprintf("%d %s", amount, currency)
}

var names = map[string]string{
	"PAYMENT_STATUS_PENDING":                 "Being made",
	"PAYMENT_STATUS_REQUIRES_PAYMENT":        "Waiting to be paid",
	"PAYMENT_STATUS_REQUIRES_ACTION":         "Waiting for 3-D Secure",
	"PAYMENT_STATUS_PROCESSING":              "Being confirmed",
	"PAYMENT_STATUS_SUCCEEDED":               "Paid",
	"PAYMENT_STATUS_CANCELED":                "Canceled",
	"FLOW_CHECKOUT":                          "Stripe Checkout",
	"FLOW_PAYMENT_INTENT":                    "Card, by Stripe",
	"FLOW_ALIPAY_PAGE":                       "Alipay",
	"FLOW_WECHAT_NATIVE":                     "WeChat Pay, QR code",
	"FLOW_WECHAT_H5":                         "WeChat Pay, on a phone",
	"FLOW_APP_STORE":                         "App Store",
	"SUBSCRIPTION_STATUS_PENDING":            "Being made",
	"SUBSCRIPTION_STATUS_INCOMPLETE":         "Waiting to be paid",
	"SUBSCRIPTION_STATUS_TRIALING":           "In its trial",
	"SUBSCRIPTION_STATUS_ACTIVE":             "Active",
	"SUBSCRIPTION_STATUS_PAST_DUE":           "Past due",
	"SUBSCRIPTION_STATUS_UNPAID":             "Unpaid",
	"SUBSCRIPTION_STATUS_CANCELED":           "Canceled",
	"SUBSCRIPTION_STATUS_INCOMPLETE_EXPIRED": "Never paid",
	"INTERVAL_DAY":                           "a day",
	"INTERVAL_WEEK":                          "a week",
	"INTERVAL_MONTH":                         "a month",
	"INTERVAL_YEAR":                          "a year",
}

var inChinese = map[string]string{
	"Try a payment": "试付一笔",
	"Simulated payments. No card is charged and no money moves.": "模拟收款：不会真的扣款，也没有资金往来。",
	"Sign out":                      "退出",
	"What to buy":                   "买什么",
	"An order":                      "下一笔订单",
	"Income of the app's.":          "金额记为应用的收入。",
	"Credit":                        "充值余额",
	"Goes to your prepaid balance.": "充进你的预付余额，在控制台的“余额”里能看到。",
	"Amount":                        "金额",
	"Currency":                      "币种",
	"The amount counts for an order and for credit.": "金额只对订单和充值余额有效，套餐按自己的价格。",
	"Pack":        "充值套餐",
	"Plan":        "订阅套餐",
	"gives":       "到账",
	"a day":       "每天",
	"a week":      "每周",
	"a month":     "每月",
	"a year":      "每年",
	"How to pay":  "怎么付",
	"Credit pack": "充值套餐",
	"Demo order":  "试付订单",
	"Stripe's own page. Pay, be declined, or cancel and come back.":                 "Stripe 的收银台。可以付款成功、被拒，或取消返回。",
	"A card form in the shop. Pay, be declined, or be asked for 3-D Secure.":        "在商店页面里刷卡。可以成功、被拒，或要求 3-D Secure 验证。",
	"CNY alone. Pay, or leave it and cancel here.":                                  "只收人民币。可以付款，也可以不付、回来取消。",
	"CNY alone. The button stands for scanning the code.":                           "只收人民币。用按钮代替扫码。",
	"CNY alone. The page that a phone's browser opens.":                             "只收人民币。手机浏览器里打开的付款页。",
	"Packs and plans that the App Store sells, bought at once as in an iPhone app.": "只卖在 App Store 上架的套餐，点了就买，和在 iPhone 应用里一样。",
	"Make the payment":           "提交",
	"Your payments":              "你的付款",
	"Your subscriptions":         "你的订阅",
	"None yet.":                  "还没有。",
	"Pay":                        "去付款",
	"Payment":                    "付款",
	"State":                      "状态",
	"Way":                        "方式",
	"Time":                       "时间",
	"Next period":                "下次扣款",
	"Being made":                 "正在创建",
	"Waiting to be paid":         "等待付款",
	"Waiting for 3-D Secure":     "等待 3-D Secure 验证",
	"Being confirmed":            "确认中",
	"Paid":                       "已付款",
	"Canceled":                   "已取消",
	"Card, by Stripe":            "银行卡（Stripe）",
	"Stripe Checkout":            "Stripe 收银台",
	"Alipay":                     "支付宝",
	"WeChat Pay, QR code":        "微信支付（扫码）",
	"WeChat Pay, on a phone":     "微信支付（手机网页）",
	"In its trial":               "试用中",
	"Active":                     "生效中",
	"Past due":                   "扣款失败，重试中",
	"Unpaid":                     "未付清",
	"Never paid":                 "未付款，已失效",
	"The last attempt failed:":   "上一次付款失败：",
	"Refunded":                   "已退款",
	"Disputed":                   "有争议",
	"Open the simulated cashier": "打开模拟收银台",
	"It opens in a new tab. This page follows by itself.": "会在新标签页打开，本页会自己更新。",
	"Cancel the payment":                   "取消这笔付款",
	"See it in the console, and refund it": "到控制台查看和退款",
	"Back to the shop":                     "返回试付页",
	"Dispute":                              "争议",
	"What the customer's bank may do to a card payment, which nobody can do to a real one from here.": "模拟持卡人的银行会做的事，真实付款不能这样操作。",
	"The customer disputes it": "持卡人提出争议",
	"The bank finds for us":    "银行判我们赢",
	"The bank finds for them":  "银行判我们输",
	"The bank took the dispute. It is among the disputes in the console in a moment.":                   "银行已受理争议，稍后会出现在控制台的“争议”里。",
	"The bank decided. The console says so in a moment.":                                                "银行已作出决定，控制台稍后会更新。",
	"The simulated bank did not take that: the payment is disputed already, or its dispute is decided.": "模拟银行没有受理：这笔付款已经有争议，或者争议已经判定。",
	"Back to the payment":                                          "返回这笔付款",
	"That did not work":                                            "没有成功",
	"Something did not answer. Try again.":                         "有服务没有响应，请再试一次。",
	"ward cannot be reached. Try again.":                           "暂时连不上 ward，请再试一次。",
	"ward did not sign you in.":                                    "ward 没有完成登录。",
	"The simulated cashier cannot be reached.":                     "暂时连不上模拟收银台。",
	"Sign in again":                                                "请重新登录",
	"Sign in":                                                      "登录",
	"Signed out":                                                   "已退出",
	"Your sign-in has lapsed, and nothing was done.":               "登录已过期，刚才的操作没有执行。",
	"This sign-in was not started here, or took too long.":         "这次登录不是从这里发起的，或者用时太久。",
	"You have no access":                                           "你没有访问权限",
	"This page is for the administrators of till's console alone.": "这个页面只给 till 控制台的管理员使用。",
	"Sign in with another account":                                 "换一个账号登录",
	"Choose a way to pay.":                                         "请选择付款方式。",
	"Choose what to buy.":                                          "请选择要买什么。",
	"Give an amount such as 12.50.":                                "请填写金额，例如 12.50。",
	"A plan is paid at Stripe Checkout or in the App Store.":       "订阅套餐只能用 Stripe 收银台或 App Store 付款。",
	"The App Store does not sell this. Choose a pack or a plan that it does.": "App Store 没有上架这一项，请选择标有 App Store 的套餐。",
	"This payment is somebody else's: look at it in the console.":             "这笔付款不是你的，请到控制台查看。",
	"Only a card payment can be disputed.":                                    "只有银行卡付款才能提出争议。",
}
