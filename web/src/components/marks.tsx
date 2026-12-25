import { EntityIcon } from "@luminyra/console/entity-icon";
import { color } from "@luminyra/console/lib/chart-colors";
import { AppWindow, CreditCard, QrCode, Wallet } from "lucide-react";

// The providers wear icons of the console's own set, not their logos, whose
// owners allow only uses they agreed to. A provider has one color everywhere.
const providers: Record<string, { icon: typeof CreditCard; slot: number }> = {
  stripe: { icon: CreditCard, slot: 3 },
  alipay: { icon: Wallet, slot: 2 },
  wechatpay: { icon: QrCode, slot: 0 },
  appstore: { icon: AppWindow, slot: 4 },
};

export const providerColor = (provider: string) => color(providers[provider]?.slot ?? -1);

export function ProviderTile({ provider, className }: { provider: string; className?: string }) {
  const Icon = providers[provider]?.icon ?? CreditCard;
  return <EntityIcon kind="payment" mark={<Icon />} color={providers[provider] && providerColor(provider)} className={className} />;
}
