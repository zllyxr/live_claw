<template>
  <view class="sports-detail-page">
    <view v-if="bundle" class="content-wrap" :inert="!!selectedOption" :aria-hidden="!!selectedOption">
      <view class="scoreboard">
        <image class="stadium" src="/static/art/sports/stadium-night.webp" mode="aspectFill" aria-hidden="true" />
        <view class="stadium-shade" aria-hidden="true" />
        <view class="scoreboard-head">
          <text class="league">{{ textOf(match, ["competition", "league_name"], t("commerce.sportsDetail.sportsEvent")) }}</text>
          <view v-if="match.status_text" class="match-status" :class="{ live: Number(match.is_live) === 1 }">
            <view class="status-dot" /><text>{{ match.status_text }}</text>
            <text v-if="match.live_minute" class="live-minute">{{ match.live_minute }}'</text>
          </view>
        </view>
        <view class="matchup">
          <view class="team">
            <view class="crest"><SafeImage class="team-logo" :src="match.home_logo" fallback="/static/icons/league-default.svg" mode="aspectFit" /></view>
            <text class="team-name">{{ match.home_name || t("commerce.sportsDetail.homeTeam") }}</text>
          </view>
          <view class="score">
            <text class="score-value">{{ scoreText }}</text>
            <text class="kickoff">{{ textOf(match, ["kickoff_text", "match_time"]) }}</text>
          </view>
          <view class="team">
            <view class="crest"><SafeImage class="team-logo" :src="match.away_logo" fallback="/static/icons/league-default.svg" mode="aspectFit" /></view>
            <text class="team-name">{{ match.away_name || t("commerce.sportsDetail.awayTeam") }}</text>
          </view>
        </view>
        <view class="scoreboard-foot">
          <view v-if="isLive" class="close-time" role="status">
            <text class="inplay-badge">{{ t("commerce.sportsDetail.inplay") }}</text>
            <text :class="{ countdown: betOpen }">{{ liveStateText }}</text>
          </view>
          <view v-else-if="betOpen" class="close-time">
            <view class="clock-icon" aria-hidden="true" />
            <text>{{ t("commerce.sportsDetail.untilClose") }}</text><text class="countdown">{{ countdownText }}</text>
          </view>
          <text v-else class="closed-label">{{ t("commerce.sportsDetail.marketClosed") }}</text>
          <button class="record-link" @tap="openRecord">{{ t("commerce.sportsDetail.betRecords") }}<view class="arrow" aria-hidden="true" /></button>
        </view>
      </view>

      <view class="section-head">
        <text class="section-title">{{ t("commerce.sportsDetail.markets") }}</text>
        <text v-if="markets.length" class="section-count">{{ t("commerce.common.itemCount").replace("{count}", String(markets.length)) }}</text>
      </view>
      <view v-if="markets.length" class="market-list">
        <view v-for="market in markets" :key="marketKey(market)" class="market-card">
          <button class="market-heading" :aria-expanded="!collapsed.has(marketKey(market))" @tap="toggleMarket(market)">
            <text>{{ market.market_name || t("commerce.sportsDetail.market") }}</text>
            <view class="chevron" :class="{ folded: collapsed.has(marketKey(market)) }" aria-hidden="true" />
          </button>
          <view v-if="!collapsed.has(marketKey(market))" class="option-grid" :class="gridClass(market)">
            <button v-for="option in market.options" :key="String(option.id || option.option_code)"
              :id="'sports-option-' + option.id" class="option" :tabindex="optionSelectable(option) ? 0 : -1"
              :class="{ active: selectedOption && String(selectedOption.id) === String(option.id), suspended: isSuspended(option) }"
              :disabled="!optionSelectable(option)" :aria-pressed="!!selectedOption && String(selectedOption.id) === String(option.id)"
              @tap="selectOption(option, market)">
              <text class="option-name">{{ option.option_name || option.option_code || t("commerce.common.betOption") }}</text>
              <text class="odds">{{ isSuspended(option) ? t("commerce.sportsDetail.suspended") : option.odds || "–" }}</text>
            </button>
          </view>
        </view>
      </view>
      <view v-else class="empty-card">
        <text>{{ isLive ? t("commerce.sportsDetail.noLiveMarkets") : t("commerce.sportsDetail.noMarkets") }}</text>
        <text v-if="isLive" class="empty-hint">{{ t("commerce.sportsDetail.noLiveMarketsDescription") }}</text>
      </view>
    </view>
    <view v-else-if="loading" class="loading-card" role="status">
      <text>{{ t("commerce.sportsDetail.loadingMarkets") }}</text>
      <view class="skeleton-head" /><view class="skeleton-row" /><view class="skeleton-row" />
    </view>
    <view v-else class="empty-card" role="status">
      <text>{{ loadError || t("commerce.sportsDetail.loadFailed") }}</text>
      <button class="retry-button" @tap="load">{{ t("commerce.common.refresh") }}</button>
    </view>

    <view v-if="selectedOption" class="sheet-layer">
      <view class="sheet-shade" aria-hidden="true" @tap="dismissSelection" @touchmove.stop.prevent />
      <view class="bet-sheet" role="dialog" aria-modal="true" :aria-label="t('commerce.sportsDetail.confirmBet')">
        <view class="sheet-heading">
          <view class="selection">
            <text class="selection-market">{{ selectedMarketName }}</text>
            <text class="selection-name">{{ selectedOption.option_name || selectedOption.option_code }}</text>
            <text v-if="match.home_name && match.away_name" class="selection-match">{{ match.home_name }} · {{ match.away_name }}</text>
          </view>
          <view class="selected-odds">
            <text>{{ t("commerce.common.odds") }}</text>
            <text v-if="priceChanged && confirmedQuote?.odds" class="old-price">{{ t("commerce.sportsDetail.previousOdds").replace("{odds}", confirmedQuote.odds) }}</text>
            <text class="price" :class="{ changed: priceChanged }">{{ selectedSuspended ? t("commerce.sportsDetail.suspended") : selectedOption.odds || "–" }}</text>
          </view>
          <button id="sports-sheet-dismiss" class="dismiss" tabindex="0" :aria-label="t('misc.common.cancel')" :disabled="submitting" @tap="dismissSelection"><view class="cross" aria-hidden="true" /></button>
        </view>
        <view v-if="priceChanged || selectedSuspended" class="quote-notice" role="alert">
          <text>{{ selectedSuspended ? t("commerce.sportsDetail.marketSuspended") : t("commerce.sportsDetail.quoteChanged") }}</text>
        </view>
        <view class="amount-labels">
          <text class="amount-label">{{ t("commerce.common.betAmount") }}</text>
          <text class="balance">{{ t("commerce.common.balance") }} {{ bundle?.coin || "0" }} {{ t("commerce.common.coin") }}</text>
        </view>
        <view class="amount-field">
          <input v-model.trim="amount" class="amount-input" type="number" :disabled="submitting || !betOpen"
            :aria-label="t('commerce.common.betAmount')" :placeholder="t('commerce.common.enterValue')" />
          <text>{{ t("commerce.common.coin") }}</text>
        </view>
        <view class="amount-presets">
          <button v-for="preset in amountPresets" :key="preset" class="amount-preset" tabindex="0"
            :class="{ active: amount === preset }" :aria-pressed="amount === preset"
            :aria-label="t('commerce.common.betAmount') + ' ' + preset" :disabled="submitting || !betOpen"
            @tap="selectPreset(preset)">{{ preset }}</button>
        </view>
        <button class="submit-button" tabindex="0" :disabled="!canSubmit" @tap="submit">
          {{ submitButtonText }}
        </button>
      </view>
    </view>
  </view>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { onBackPress, onHide, onLoad, onPullDownRefresh, onShow, onUnload } from "@dcloudio/uni-app";
import SafeImage from "@/components/SafeImage.vue";
import { ApiError } from "@/api/client";
import { getSportsBetMarkets, newSportsBetTraceId, submitSportsBet } from "@/api/services";
import type {
  SportsMarket,
  SportsMarketBundle,
  SportsMarketOption,
  SportsMatch
} from "@/types/api";
import { requireLogin } from "@/utils/session";
import { useI18n } from "@/i18n";

const { t } = useI18n();

const matchId = ref("");
const bundle = ref<SportsMarketBundle>();
const selectedOption = ref<SportsMarketOption>();
const selectedMarket = ref<SportsMarket>();
const amount = ref("");
const amountPresets = ["100", "500", "1000", "5000"] as const;
const loading = ref(true);
const loadError = ref("");
const collapsed = ref(new Set<string>());
const submitting = ref(false);
const remainingSeconds = ref(0);
/** The quote the user saw when choosing the option or last accepting a change. */
const confirmedQuote = ref<{ optionId: string; version: string; odds: string }>();
let timer: ReturnType<typeof setInterval> | undefined;
let refreshTimer: ReturnType<typeof setTimeout> | undefined;
let pageVisible = false;
/** One confirmation keeps one trace id, so retries never create a second order. */
let pendingTrace: { key: string; id: string } | undefined;
const QUOTE_CHANGED = 1013;
const QUOTE_SUSPENDED = 1014;

const match = computed<SportsMatch>(() => bundle.value?.match || {});
const markets = computed(() => bundle.value?.markets || []);
const betOpen = computed(() => {
  const value = bundle.value?.bet_open ?? bundle.value?.bet_enabled;
  return Number(value) === 1 && (bundle.value?.close_countdown == null || remainingSeconds.value > 0);
});
const isLive = computed(() => bundle.value?.phase === "live");
const liveStateText = computed(() => {
  if (betOpen.value) return String(bundle.value?.bet_status_text || t("commerce.sportsDetail.inplay"));
  switch (bundle.value?.inplay_state) {
    case "suspended": return t("commerce.sportsDetail.marketSuspended");
    case "stale": return t("commerce.sportsDetail.updating");
    case "open": return t("commerce.sportsDetail.displayOnly");
    default: return t("commerce.sportsDetail.liveClosed");
  }
});
const selectedSuspended = computed(() => isSuspended(selectedOption.value));
const priceChanged = computed(() => {
  const option = selectedOption.value;
  const quote = confirmedQuote.value;
  if (!option || !quote) return false;
  return String(option.quote_version ?? "") !== quote.version || String(option.odds ?? "") !== quote.odds;
});
const canSubmit = computed(() => !!selectedOption.value?.id && betOpen.value && !submitting.value &&
  !selectedSuspended.value && Number.isSafeInteger(Number(amount.value)) && Number(amount.value) > 0);
const submitButtonText = computed(() => {
  if (submitting.value) return t("commerce.common.submitting");
  if (!betOpen.value) return isLive.value ? liveStateText.value : t("commerce.sportsDetail.marketClosed");
  if (selectedSuspended.value) return t("commerce.sportsDetail.marketSuspended");
  if (priceChanged.value) return t("commerce.sportsDetail.acceptNewOdds");
  return t("commerce.sportsDetail.confirmBet");
});
const scoreText = computed(() => {
  const started = match.value.has_started === 1 || match.value.has_started === "1";
  if (!started) {
    return "VS";
  }
  if (match.value.score_text) {
    return String(match.value.score_text);
  }
  const home = textOf(match.value, ["home_score"], "-");
  const away = textOf(match.value, ["away_score"], "-");
  return `${home} : ${away}`;
});
const selectedMarketName = computed(() =>
  String(selectedMarket.value?.market_name || selectedMarket.value?.market_code || t("commerce.sportsDetail.markets"))
);
const countdownText = computed(() => {
  const seconds = Math.max(0, remainingSeconds.value);
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  const rest = seconds % 60;
  return [hours, minutes, rest].map((value) => String(value).padStart(2, "0")).join(":");
});

function textOf(source: Record<string, unknown>, keys: string[], fallback = "") {
  for (const key of keys) {
    const value = source[key];
    if (value !== undefined && value !== null && String(value).trim()) {
      return String(value);
    }
  }
  return fallback;
}

function isSuspended(option?: SportsMarketOption) {
  return Number(option?.suspended) === 1;
}

function optionSelectable(option: SportsMarketOption) {
  return betOpen.value && !!option.id && !isSuspended(option);
}

function rememberQuote(option: SportsMarketOption) {
  confirmedQuote.value = {
    optionId: String(option.id),
    version: String(option.quote_version ?? ""),
    odds: String(option.odds ?? "")
  };
}

function marketKey(market: SportsMarket) {
  return String(market.id || market.market_code);
}

function toggleMarket(market: SportsMarket) {
  const key = marketKey(market);
  if (collapsed.value.has(key)) collapsed.value.delete(key);
  else collapsed.value.add(key);
}

function gridClass(market: SportsMarket) {
  const options = market.options || [];
  if (options.length === 1) return "single";
  if (options.length === 2 || options.length === 4) return "paired";
  const longLabels = options.some(option => String(option.option_name || option.option_code || "").length > 12);
  if (!longLabels) return "";
  return options.length === 3 ? "single" : "paired";
}

function startCountdown() {
  clearInterval(timer);
  remainingSeconds.value = Math.max(0, Number(bundle.value?.close_countdown) || 0);
  if (!remainingSeconds.value || !betOpen.value) return;
  const closesAt = Date.now() + remainingSeconds.value * 1000;
  timer = setInterval(() => {
    remainingSeconds.value = Math.max(0, Math.ceil((closesAt - Date.now()) / 1000));
    if (!remainingSeconds.value) clearInterval(timer);
  }, 1000);
}

function clearSelection() {
  selectedOption.value = undefined;
  selectedMarket.value = undefined;
  confirmedQuote.value = undefined;
  pendingTrace = undefined;
  amount.value = "";
}

function dismissSelection() {
  if (!submitting.value) clearSelection();
}

function selectPreset(preset: (typeof amountPresets)[number]) {
  if (betOpen.value && !submitting.value) amount.value = preset;
}

// #ifdef H5
function sheetKeys(event: KeyboardEvent) {
  if (event.key === "Escape") {
    event.preventDefault();
    dismissSelection();
    return;
  }
  if (event.key !== "Tab") return;
  const buttons = document.querySelectorAll<HTMLElement>(".bet-sheet [tabindex='0']:not([disabled]), .bet-sheet input:not(:disabled)");
  const first = buttons[0];
  const last = buttons[buttons.length - 1];
  if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last?.focus(); }
  if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first?.focus(); }
}

watch(() => selectedOption.value?.id, async (id, previous) => {
  if (id) document.addEventListener("keydown", sheetKeys);
  else document.removeEventListener("keydown", sheetKeys);
  await nextTick();
  document.getElementById(id ? "sports-sheet-dismiss" : "sports-option-" + previous)?.focus({ preventScroll: true });
});
// #endif

let requestSerial = 0;
async function load(silent = false) {
  if (!requireLogin() || !matchId.value) {
    loading.value = false;
    uni.stopPullDownRefresh();
    return;
  }
  const serial = ++requestSerial;
  if (!silent) {
    loading.value = true;
    loadError.value = "";
  }
  try {
    const next = await getSportsBetMarkets(matchId.value);
    if (serial !== requestSerial) return;
    bundle.value = next;
    if (selectedOption.value) {
      // Keep the open sheet in sync: a new price or a suspension is shown in
      // place and must be confirmed again; a withdrawn option closes the sheet.
      const market = next?.markets?.find(item => selectedMarket.value && marketKey(item) === marketKey(selectedMarket.value));
      const option = market?.options?.find(item => String(item.id) === String(selectedOption.value?.id));
      if (!option) {
        if (!submitting.value) {
          clearSelection();
          uni.showToast({ title: t("commerce.sportsDetail.currentMarketClosed"), icon: "none" });
        }
      } else {
        selectedMarket.value = market;
        selectedOption.value = option;
      }
    }
    startCountdown();
  } catch (error: any) {
    if (serial !== requestSerial) return;
    if (!silent) loadError.value = error?.message || t("commerce.sportsDetail.loadFailed");
    if (bundle.value && !silent) uni.showToast({ title: loadError.value, icon: "none" });
  } finally {
    if (serial === requestSerial) {
      loading.value = false;
      uni.stopPullDownRefresh();
    }
  }
}

function stopRefresh() {
  clearTimeout(refreshTimer);
  refreshTimer = undefined;
}

// Poll only while the page is visible. All viewers read the same server
// snapshot, so polling never adds upstream requests.
function scheduleRefresh() {
  stopRefresh();
  if (!pageVisible) return;
  const seconds = Math.max(5, Number(bundle.value?.refresh_seconds) || 60);
  refreshTimer = setTimeout(async () => {
    if (!pageVisible) return;
    await load(true);
    scheduleRefresh();
  }, seconds * 1000);
}

async function resumeRefresh() {
  pageVisible = true;
  stopRefresh();
  await load(!!bundle.value);
  scheduleRefresh();
}

function pauseRefresh() {
  pageVisible = false;
  stopRefresh();
}

// #ifdef H5
function visibilityChanged() {
  if (document.hidden) pauseRefresh();
  else void resumeRefresh();
}
// #endif

function selectOption(option: SportsMarketOption, market: SportsMarket) {
  if (!betOpen.value) {
    uni.showToast({ title: isLive.value ? liveStateText.value : t("commerce.sportsDetail.currentMarketClosed"), icon: "none" });
    return;
  }
  if (isSuspended(option)) {
    uni.showToast({ title: t("commerce.sportsDetail.marketSuspended"), icon: "none" });
    return;
  }
  selectedOption.value = option;
  selectedMarket.value = market;
  rememberQuote(option);
  pendingTrace = undefined;
}

function applyReturnedQuotes(info: unknown[]) {
  const payload = (info?.[0] || {}) as { options?: SportsMarketOption[] };
  const latest = payload.options?.find(item => String(item.id) === String(selectedOption.value?.id));
  if (latest && selectedOption.value) {
    selectedOption.value = { ...selectedOption.value, ...latest };
  }
}

async function submit() {
  const option = selectedOption.value;
  if (!requireLogin() || !canSubmit.value || !option?.id) return;
  const key = [matchId.value, option.id, option.quote_version ?? "", amount.value].join("|");
  if (!pendingTrace || pendingTrace.key !== key) {
    pendingTrace = { key, id: newSportsBetTraceId(option.id) };
  }
  // Pressing the button is the user's confirmation of the price shown now.
  rememberQuote(option);
  submitting.value = true;
  try {
    await submitSportsBet({
      matchId: matchId.value,
      optionId: option.id,
      amount: amount.value,
      quoteVersion: option.quote_version,
      clientTraceId: pendingTrace.id
    });
    pendingTrace = undefined;
    uni.showToast({ title: t("commerce.sportsDetail.betSuccess"), icon: "none" });
    clearSelection();
    await load(true);
  } catch (error: any) {
    const code = error instanceof ApiError ? error.code : -1;
    // A network failure or an in-progress lock leaves the outcome unknown:
    // keep the trace so the retry returns the same order instead of a new one.
    if (![-1, 500, 1001].includes(code)) pendingTrace = undefined;
    if (code === QUOTE_CHANGED || code === QUOTE_SUSPENDED) {
      applyReturnedQuotes(error.info);
      uni.showToast({ title: error.message, icon: "none" });
      await load(true);
    } else {
      uni.showToast({ title: error?.message || t("commerce.sportsDetail.betFailed"), icon: "none" });
    }
  } finally {
    submitting.value = false;
  }
}

function openRecord() {
  uni.navigateTo({
    url: `/pages/sports/record?match_id=${encodeURIComponent(matchId.value)}`
  });
}

onLoad((query) => {
  matchId.value = String(query?.match_id || "");
  uni.setNavigationBarTitle({ title: t("commerce.sportsDetail.navigationTitle") });
  // #ifdef H5
  document.addEventListener("visibilitychange", visibilityChanged);
  // #endif
});

// onShow also runs after onLoad, so it performs the first load.
onShow(() => { void resumeRefresh(); });
onHide(pauseRefresh);

onPullDownRefresh(() => load(!!bundle.value));

onBackPress(() => {
  if (!selectedOption.value) return false;
  dismissSelection();
  return true;
});

onUnload(() => {
  requestSerial++;
  pauseRefresh();
  clearInterval(timer);
  // #ifdef H5
  document.removeEventListener("keydown", sheetKeys);
  document.removeEventListener("visibilitychange", visibilityChanged);
  // #endif
});
</script>

<style scoped>
.sports-detail-page {
  --forest: #0c5142;
  --ink-sports: #142a30;
  --muted-sports: #52656a;
  min-height: 100vh;
  padding: 14px 14px calc(28px + env(safe-area-inset-bottom));
  color: var(--ink-sports);
  background: #f0f4f3;
}
.content-wrap, .loading-card, .empty-card { max-width: 680px; margin: 0 auto; }

.scoreboard {
  position: relative;
  isolation: isolate;
  overflow: hidden;
  border-radius: 18px;
  color: #fff;
  background: linear-gradient(118deg, #10292e 4%, #163e38 65%, #1b5142);
}
.stadium, .stadium-shade { position: absolute; inset: 0; width: 100%; height: 100%; pointer-events: none; }
.stadium { z-index: -2; }
.stadium-shade { z-index: -1; background: linear-gradient(180deg, rgba(4,19,29,.38), rgba(1,24,26,.20) 47%, rgba(1,22,26,.76)); }
.scoreboard-head, .scoreboard-foot, .section-head, .sheet-heading, .amount-labels, .amount-field {
  display: flex; align-items: center; justify-content: space-between; gap: 12px;
}
.scoreboard-head { min-height: 46px; margin: 0 17px; border-bottom: 1px solid rgba(255,255,255,.12); }
.league { font-size: 14px; line-height: 1.35; font-weight: 700; overflow-wrap: anywhere; }
.match-status { display: flex; align-items: center; gap: 6px; flex-shrink: 0; color: #e0ece7; font-size: 12px; }
.status-dot { width: 6px; height: 6px; border-radius: 50%; background: #b2c6c2; }
.match-status.live .status-dot { background: #bbef87; box-shadow: 0 0 0 3px rgba(187,239,135,.15); }
.matchup { display: grid; grid-template-columns: minmax(0,1fr) auto minmax(0,1fr); gap: 8px; align-items: start; padding: 19px 13px 18px; }
.team, .score { display: flex; min-width: 0; flex-direction: column; align-items: center; text-align: center; }
.crest { display: grid; place-items: center; width: 50px; height: 50px; padding: 6px; border: 2px solid #cedbd5; border-radius: 50%; background: #fff; }
.team-logo { width: 100%; height: 100%; }
.team-name { margin-top: 8px; font-size: 14px; font-weight: 700; line-height: 1.25; overflow-wrap: anywhere; }
.score { align-self: center; max-width: 120px; }
.score-value { font-size: clamp(29px, 8vw, 40px); line-height: 1; font-weight: 800; font-variant-numeric: tabular-nums; letter-spacing: -.04em; }
.kickoff { margin-top: 7px; color: #c6d8d2; font-size: 12px; line-height: 1.3; font-variant-numeric: tabular-nums; }
.scoreboard-foot { min-height: 44px; padding: 0 17px; gap: 6px; border-top: 1px solid rgba(255,255,255,.12); background: rgba(2,24,26,.30); }
.close-time, .record-link { display: flex; align-items: center; gap: 6px; }
.close-time, .closed-label { color: #d5e4df; font-size: 12px; }
.live-minute { color: #dcf5b6; font-weight: 700; font-variant-numeric: tabular-nums; }
.inplay-badge { padding: 1px 6px; border-radius: 4px; background: #bbef87; color: #0c3b30; font-size: 11px; font-weight: 750; }
.empty-hint { display: block; margin-top: 6px; font-size: 12px; color: var(--muted-sports); }
.option.suspended .odds { color: #8a6d1f; font-size: 13px; }
.old-price { color: var(--muted-sports); font-size: 12px; text-decoration: line-through; }
.price.changed { color: #b4551d; }
.quote-notice { margin-top: 12px; padding: 9px 11px; border-radius: 8px; background: #fff4e5; color: #8a4b12; font-size: 13px; line-height: 1.4; }
.countdown { color: #dcf5b6; font-variant-numeric: tabular-nums; font-weight: 700; }
.clock-icon { position: relative; width: 13px; height: 13px; border: 1.5px solid currentColor; border-radius: 50%; }
.clock-icon::after { content: ""; position: absolute; left: 4px; top: 2px; width: 3px; height: 4px; border-left: 1px solid; border-bottom: 1px solid; }
.record-link { min-height: 44px; padding: 0 2px; color: #fff; font-size: 12px; font-weight: 600; }
.arrow, .chevron { width: 7px; height: 7px; border: solid currentColor; border-width: 1.5px 1.5px 0 0; }
.arrow { transform: rotate(45deg); }

.section-head { margin: 24px 2px 10px; }
.section-title { font-size: 20px; line-height: 1.2; letter-spacing: -.025em; font-weight: 750; }
.section-count { font-size: 12px; color: var(--muted-sports); }
.market-list { display: grid; gap: 10px; }
.market-card { min-width: 0; padding: 0 12px; border: 1px solid #dae3df; border-radius: 13px; background: #fff; }
.market-heading { width: 100%; min-height: 44px; gap: 12px; color: var(--ink-sports); font-size: 15px; font-weight: 700; white-space: normal; }
.market-heading > text { flex: 1; text-align: left; overflow-wrap: anywhere; line-height: 1.4; }
.chevron { flex: 0 0 auto; margin-right: 4px; color: #657b74; transform: rotate(-45deg); }
.chevron.folded { transform: rotate(135deg); }
.option-grid { display: grid; grid-template-columns: repeat(3,minmax(0,1fr)); gap: 6px; padding-bottom: 12px; }
.option-grid.paired { grid-template-columns: repeat(2,minmax(0,1fr)); }
.option-grid.single { grid-template-columns: minmax(0,1fr); }
.option {
  min-width: 0; min-height: 52px; padding: 7px 5px;
  flex-direction: column; gap: 3px;
  border: 1px solid #dce7e2; border-radius: 8px;
  background: #f4f8f5; color: var(--ink-sports); line-height: 1.16; white-space: normal;
}
.market-heading:focus-visible, .option:focus-visible, .dismiss:focus-visible, .amount-preset:focus-visible, .submit-button:focus-visible { outline: 2px solid #338362; outline-offset: -2px; }
.option-name { width: 100%; font-size: 12px; line-height: 1.3; overflow-wrap: anywhere; }
.odds, .price { color: var(--forest); font-size: 17px; font-weight: 750; font-variant-numeric: tabular-nums; }
.paired .option, .single .option { flex-direction: row; padding: 9px 11px; gap: 6px; }
.paired .option-name, .single .option-name { flex: 1; text-align: left; }
.option.active, .option:active:not([disabled]) { background: #dcf0d7; border-color: #2d7357; }
.option[disabled] { background: #f3f5f4; border-color: #e3e7e5; color: #5b6965; }
.option[disabled] .odds { color: #5b6965; }
.loading-card, .empty-card { padding: 25px 20px; border: 1px solid #dae3df; border-radius: 14px; background: #fff; color: var(--muted-sports); font-size: 14px; line-height: 1.5; }
.empty-card { text-align: center; }
.skeleton-head, .skeleton-row { height: 15px; margin-top: 14px; border-radius: 4px; background: #eaf0ed; }
.skeleton-head { width: 46%; }
.skeleton-row { height: 40px; }
.retry-button { min-height: 44px; margin: 8px auto 0; color: var(--forest); font-weight: 700; }

.sheet-layer, .sheet-shade { position: fixed; inset: 0; }
.sheet-layer { z-index: 60; display: flex; align-items: flex-end; justify-content: center; }
.sheet-shade { touch-action: none; background: rgba(9,27,29,.44); }
.bet-sheet {
  position: relative; overflow-y: auto; width: 100%; max-width: 680px;
  max-height: calc(100% - 44px); padding: 18px 18px calc(16px + env(safe-area-inset-bottom));
  border-radius: 20px 20px 0 0; background: #fff; box-shadow: 0 -6px 35px rgba(14,42,43,.12);
}
.sheet-heading { padding-bottom: 14px; border-bottom: 1px solid #e1e8e4; }
.selection, .selected-odds { display: flex; min-width: 0; flex-direction: column; gap: 3px; }
.selection { flex: 1; }
.selection-market, .selection-match, .selected-odds, .balance { color: var(--muted-sports); font-size: 12px; }
.selection-match { overflow-wrap: anywhere; line-height: 1.35; }
.selection-name { font-size: 20px; line-height: 1.3; font-weight: 750; overflow-wrap: anywhere; }
.selected-odds { align-items: flex-end; }
.price { font-size: 21px; }
.dismiss { flex-shrink: 0; width: 44px; height: 44px; color: #415a52; border-radius: 50%; background: #f0f4f2; }
.cross { position: relative; width: 14px; height: 14px; }
.cross::before, .cross::after { content: ""; position: absolute; top: 6px; left: 0; width: 14px; height: 2px; background: currentColor; transform: rotate(45deg); }
.cross::after { transform: rotate(-45deg); }
.amount-labels { margin: 15px 0 7px; flex-wrap: wrap; gap: 4px 10px; }
.amount-label { font-size: 14px; font-weight: 700; }
.amount-field { min-height: 46px; padding: 0 12px; border: 1px solid #a2b7ac; border-radius: 9px; color: var(--muted-sports); font-size: 13px; }
.amount-field:focus-within { outline: 2px solid var(--forest); outline-offset: -1px; }
.amount-input { flex: 1; width: 0; height: 44px; font-size: 17px; color: var(--ink-sports); font-variant-numeric: tabular-nums; }
.amount-presets { display: grid; grid-template-columns: repeat(4,minmax(0,1fr)); gap: 6px; margin-top: 8px; }
.amount-preset { min-width: 0; min-height: 44px; border: 1px solid #dce7e2; border-radius: 8px; background: #f4f8f5; color: var(--forest); font-size: 14px; font-weight: 650; font-variant-numeric: tabular-nums; }
.amount-preset.active { border-color: #2d7357; background: #dcf0d7; }
.amount-preset[disabled] { color: #63736c; background: #f3f5f4; border-color: #e3e7e5; }
.submit-button { margin-top: 12px; min-height: 46px; width: 100%; padding: 8px 12px; border-radius: 10px; background: var(--forest); color: #fff; font-size: 16px; font-weight: 700; }
.submit-button[disabled] { color: #586861; background: #e4eae6; }
</style>
