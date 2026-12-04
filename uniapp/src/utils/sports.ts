import { t } from "@/i18n";

export function inplayStatusText(state?: string, betOpen?: string | number) {
  switch (state) {
    case "open":
      if (betOpen == null) return t("commerce.sportsDetail.inplay");
      return Number(betOpen) === 1 ? t("commerce.sportsDetail.liveOpen") : t("commerce.sportsDetail.displayOnly");
    case "display_only": return t("commerce.sportsDetail.displayOnly");
    case "no_markets": return t("commerce.sportsDetail.noLiveMarkets");
    case "suspended": return t("commerce.sportsDetail.suspended");
    case "stale": return t("commerce.sportsDetail.updating");
    default: return t("commerce.sportsDetail.liveClosed");
  }
}
