import { useSession } from "@/context/session";
import { useApps } from "@/hooks/use-apps";
import { useLabel } from "@/hooks/use-label";

export const paymentStatuses = ["pending", "requires_payment", "requires_action", "processing", "succeeded", "canceled"];
export const subscriptionStatuses = ["pending", "incomplete", "trialing", "active", "past_due", "unpaid", "canceled", "incomplete_expired"];
export const providers = ["stripe", "alipay", "wechatpay"];
export const outcomes = ["success", "failed", "pending"];
export const actions = ["payment.refund", "credit.grant", "subscription.cancel", "subscription.resume", "reconciliation.run", "provider.update", "provider.switch", "provider.rollback", "provider.delete", "app.create", "app.update", "app.delete", "app.ward_key", "app.webhook_secret", "key.create", "key.revoke", "plan.update", "plan.delete", "pack.update", "pack.delete", "test_data.delete"];

// useOptions turns till's words, apps and currencies into what a filter
// offers.
export function useOptions() {
  const label = useLabel();
  const { me } = useSession();
  const apps = useApps();
  const plain = (values: string[]) => values.map((value) => ({ value, label: value }));
  return {
    words: (group: string, values: string[]) => values.map((value) => ({ value, label: label(group, value) })),
    apps: me.apps.map((id) => ({ value: id, label: apps(id).name })),
    currencies: plain(me.currencies),
  };
}
