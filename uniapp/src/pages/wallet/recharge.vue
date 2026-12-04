<template>
  <view class="safe-page recharge-page">
    <view class="balance-card">
      <view>
        <text class="label">{{ t("commerce.recharge.myCoin") }}</text>
        <text class="coin">{{ wallet?.coin || "0" }}</text>
      </view>
      <view class="balance-side">
        <text>{{ t("commerce.recharge.points") }} {{ wallet?.score || "0" }}</text>
        <button class="function-button" :disabled="loading || checkingPending" @tap="refreshAll">{{ t("commerce.common.refresh") }}</button>
      </view>
    </view>

    <view class="section-head">
      <text class="section-title">{{ t("commerce.recharge.amount") }}</text>
      <button class="function-button" @tap="openChargeDetail">{{ t("commerce.recharge.details") }}</button>
    </view>

    <view v-if="rules.length || supportsCustom" class="rule-grid">
      <view
        v-for="(rule, index) in rules"
        :key="String(rule.id || index)"
        class="rule-card"
        :class="{ active: selectedRuleIndex === index }"
        @tap="selectedRuleIndex = index"
      >
        <text class="rule-coin">{{ coinOf(rule) }} {{ t("commerce.common.coin") }}</text>
        <text class="rule-money">{{ rule.fiat_currency }} {{ rule.money || "0" }}</text>
        <text v-if="Number(rule.give || 0) > 0" class="give">{{ t("commerce.recharge.bonus") }} {{ rule.give }}</text>
      </view>
      <view v-if="supportsCustom" class="rule-card" :class="{ active: customSelected }" @tap="selectedRuleIndex = -1">
        <template v-if="customSelected">
          <input v-model="customInput" class="custom-input" type="text" inputmode="decimal" :maxlength="12" :focus="true"
            :aria-label="t('commerce.recharge.customAmount')" placeholder="USD" />
          <text v-if="customRule" class="rule-money">{{ coinOf(customRule) }} {{ t("commerce.common.coin") }}</text>
        </template>
        <text v-else class="rule-coin">{{ t("commerce.recharge.otherAmount") }}</text>
      </view>
    </view>
    <EmptyState
      v-else
      :title="loading ? t('commerce.recharge.loadingTiers') : t('commerce.recharge.noTiers')"
      :description="t('commerce.recharge.noTiersDescription')"
    />

    <view v-if="customSelected" class="custom-hint">
      {{ t("commerce.recharge.customHint", { min: customMinUSD, max: customMaxUSD, step: customStepUSD }) }}
    </view>

    <view class="section-head pay-head">
      <text class="section-head-start">{{ t("commerce.recharge.paymentMethod") }}</text>
      <button class="agreement-button" @tap="openAgreement">{{ t("commerce.recharge.agreement") }}</button>
    </view>

    <view v-if="payMethods.length" class="pay-list">
      <view
        v-for="(pay, index) in payMethods"
        :key="String(pay.id || index)"
        class="pay-row"
        :class="{ active: selectedPayIndex === index }"
        @tap="selectPay(index)"
      >
        <image class="pay-icon" :src="payIcon(pay)" mode="aspectFit" />
        <view class="pay-main">
          <text class="pay-name">{{ pay.name || payName(pay.id) }}</text>
          <text class="pay-description">{{ payDescription(pay) }}</text>
          <text v-if="!paymentAvailable(pay)" class="pay-preview-tag">
            {{ pay.status_text || t("commerce.recharge.configuring") }}
          </text>
        </view>
        <view class="radio" />
      </view>
    </view>
    <view v-else class="pay-empty">{{ t("commerce.recharge.noPaymentMethods") }}</view>

    <view class="charge-action">
      <button class="primary-button charge-button" :disabled="!canTapCharge" @tap="charge">
        {{ chargeButtonText }}
      </button>
      <view
        v-if="noAvailablePayment"
        class="charge-button-feedback"
        @tap="charge"
      />
    </view>

    <view v-if="pending" class="pending-card">
      <view class="pending-copy">
        <text class="pending-title">{{ t("commerce.recharge.pendingOrder") }}</text>
        <text class="pending-number">{{ pending.orderNo }}</text>
      </view>
      <view class="pending-actions">
        <CancelPaymentButton :order="mergedPendingOrder({}, pending)" :disabled="checkingPending"
          @cancelled="checkPendingOrder(true)" @refresh="checkPendingOrder(true)" />
        <button
          v-if="pending.paymentUrl || pending.channel === 'bank'"
          class="pending-continue-button"
          :disabled="checkingPending"
          @tap="resumePendingPayment"
        >
          {{ t("commerce.recharge.continuePayment") }}
        </button>
        <button
          class="pending-refresh-button"
          :disabled="checkingPending"
          @tap="checkPendingOrder(false)"
        >
          {{ checkingPending ? t("commerce.common.checking") : t("commerce.common.refreshStatus") }}
        </button>
      </view>
    </view>
  </view>
</template>

<script setup lang="ts">
import CancelPaymentButton from "@/components/CancelPaymentButton.vue";
import { computed, onBeforeUnmount, ref } from "vue";
import { onPullDownRefresh, onShow } from "@dcloudio/uni-app";
import EmptyState from "@/components/EmptyState.vue";
import {
  createCoinOrder,
  createPaymentTraceId,
  getRechargeOrderStatus,
  getWalletBalance
} from "@/api/services";
import type { RechargeOrder, WalletBalance, WalletPayMethod, WalletRule } from "@/types/api";
import { absolutizeUrl, firstText } from "@/utils/url";
import { getSession, onSessionChange, requireLogin } from "@/utils/session";
import {
  clearForeignPendingPayments,
  clearPaymentCreateAttempt,
  clearPendingPayment,
  normalizePaymentUrl,
  openPaymentCashier,
  readPaymentCreateAttempt,
  readPendingPayment,
  rechargeIsExpired,
  rechargeIsPaid,
  rechargeIsTerminal,
  rechargePaymentUrl,
  savePaymentCreateAttempt,
  savePendingPayment,
  type PendingPayment
} from "@/utils/payment";
import { useI18n } from "@/i18n";

const { t } = useI18n();

const wallet = ref<WalletBalance>();
const selectedRuleIndex = ref(0);
const customInput = ref("");
const selectedPayIndex = ref(0);
const loading = ref(false);
const submitting = ref(false);
const checkingPending = ref(false);
const pending = ref<PendingPayment>();
const walletUID = ref("");
let pendingRequestSequence = 0;
let walletRequestSequence = 0;

const payMethods = computed(() => parseList<WalletPayMethod>(wallet.value?.paylist));
const selectedPay = computed(() => payMethods.value[selectedPayIndex.value]);
const rules = computed(() => {
  const catalog = parseList<WalletRule>(wallet.value?.rules);
  const currency = selectedPay.value?.fiat_currency;
  return currency ? catalog.filter(rule => rule.fiat_currency === currency) : catalog;
});
const supportsCustom = computed(() => flagIsTrue(selectedPay.value?.custom_amount) && paymentAvailable(selectedPay.value));
const customSelected = computed(() => supportsCustom.value && selectedRuleIndex.value === -1);
const centsPerCoin = computed(() => Number(selectedPay.value?.cents_per_coin || 10));
const customMinMinor = computed(() => Math.max(centsPerCoin.value, Math.ceil(Number(selectedPay.value?.min_amount_minor || 0) / centsPerCoin.value) * centsPerCoin.value));
const customMaxMinor = computed(() => Number(selectedPay.value?.max_amount_minor || 0));
const customMinUSD = computed(() => (customMinMinor.value / 100).toFixed(2));
const customMaxUSD = computed(() => customMaxMinor.value ? (Math.floor(customMaxMinor.value / centsPerCoin.value) * centsPerCoin.value / 100).toFixed(2) : "∞");
const customStepUSD = computed(() => (centsPerCoin.value / 100).toFixed(2));
const customRule = computed<WalletRule | undefined>(() => {
  const match = /^(\d+)(?:\.(\d{1,2}))?$/.exec(customInput.value);
  if (!match) return;
  const minor = Number(match[1]) * 100 + Number((match[2] || "").padEnd(2, "0"));
  if (!Number.isSafeInteger(minor) || minor < customMinMinor.value || minor % centsPerCoin.value !== 0 ||
      (customMaxMinor.value > 0 && minor > customMaxMinor.value)) return;
  return { id: "custom", money: (minor / 100).toFixed(2), fiat_currency: "USD", coin: String(minor / centsPerCoin.value) };
});
const selectedRule = computed(() => customSelected.value ? customRule.value : rules.value[selectedRuleIndex.value]);
const noAvailablePayment = computed(
  () =>
    !loading.value &&
    walletUID.value === currentUID() &&
    Boolean(wallet.value) &&
    !payMethods.value.some((pay) => paymentAvailable(pay))
);
const canTapCharge = computed(
  () =>
    !loading.value &&
    !submitting.value &&
    !pending.value &&
    walletUID.value === currentUID() &&
    paymentAvailable(selectedPay.value) &&
    Boolean(customSelected.value ? customRule.value : ruleAvailable(selectedRule.value))
);
const chargeButtonText = computed(() => {
  if (pending.value) {
    return t("commerce.recharge.completePendingFirst");
  }
  if (noAvailablePayment.value) {
    return t("commerce.recharge.noPaymentMethods");
  }
  if (selectedPay.value && !paymentAvailable(selectedPay.value)) {
    return t("commerce.recharge.channelUnavailable");
  }
  if (!customSelected.value && selectedRule.value && !ruleAvailable(selectedRule.value)) {
    return t("commerce.recharge.tierUnavailable");
  }
  if (customSelected.value && !customRule.value) return t("commerce.recharge.customAmount");
  if (!selectedRule.value) {
    return t("commerce.recharge.selectAmount");
  }
  const coin = coinOf(selectedRule.value);
  return submitting.value
    ? t("commerce.recharge.creatingOrder")
    : t("commerce.recharge.rechargeNow").replace("{coin}", coin);
});

function parseList<T>(value: unknown): T[] {
  if (Array.isArray(value)) {
    return value as T[];
  }
  if (typeof value === "string" && value.trim()) {
    try {
      const parsed = JSON.parse(value);
      return Array.isArray(parsed) ? (parsed as T[]) : [];
    } catch {
      return [];
    }
  }
  return [];
}

function flagIsTrue(value: unknown) {
  if (value === true || value === 1) {
    return true;
  }
  return ["1", "true", "yes", "enabled", "available"].includes(
    String(value ?? "").trim().toLowerCase()
  );
}

function statusAllowsUse(value: unknown) {
  if (value === undefined || value === null || value === "") {
    return true;
  }
  return flagIsTrue(value);
}

function paymentAvailable(pay?: WalletPayMethod) {
  if (!pay) {
    return false;
  }
  const id = String(pay.id || "").trim().toLowerCase();
  if (
    !["ali", "wx", "paypal", "usdt", "bank"].includes(id) ||
    id.startsWith("preview-") ||
    flagIsTrue(pay.preview) ||
    !statusAllowsUse(pay.status)
  ) {
    return false;
  }
  if (pay.available === undefined || pay.available === null || pay.available === "") {
    return true;
  }
  return flagIsTrue(pay.available);
}

function ruleAvailable(rule?: WalletRule) {
  if (!rule) {
    return false;
  }
  const id = String(rule.id || "").trim();
  if (
    flagIsTrue(rule.preview) ||
    id.toLowerCase().startsWith("preview-") ||
    !/^[1-9]\d*$/.test(id) ||
    !statusAllowsUse(rule.status)
  ) {
    return false;
  }
  if (rule.available === undefined || rule.available === null || rule.available === "") {
    return true;
  }
  return flagIsTrue(rule.available);
}

function payName(id?: string) {
  const map: Record<string, string> = {
    ali: t("commerce.recharge.alipay"),
    wx: t("commerce.recharge.wechatPay"),
    paypal: "PayPal",
    usdt: "USDT",
    bank: t("commerce.recharge.bankTransfer")
  };
  return map[String(id || "")] || t("commerce.recharge.paymentMethod");
}

function payDescription(pay: WalletPayMethod) {
  const custom = firstText(pay.description);
  const id = String(pay.id || "").toLowerCase();
  const provider = String(pay.provider || "").toLowerCase();
  const mode = String(pay.mode || "").toLowerCase();
  const tradeType = String(pay.trade_type || "").toLowerCase();
  const network = String(pay.network || "").toLowerCase();
  const descriptor = `${provider} ${mode} ${custom}`.toLowerCase();
  if (id === "bank" || provider === "manual_bank") {
    return custom || t("commerce.recharge.bankDescription");
  }
  if (
    id === "usdt" ||
    descriptor.includes("bepusdt") ||
    descriptor.includes("usdt") ||
    tradeType.startsWith("usdt.")
  ) {
    const networkLabel =
      tradeType.includes("trc20") || network === "tron"
        ? "TRC20"
        : tradeType.includes("erc20") || network === "ethereum"
          ? "ERC20"
          : tradeType.includes("bep20") || network === "bsc"
            ? "BEP20"
            : String(pay.network || "TRC20").toUpperCase();
    return t("commerce.recharge.cryptoCashier").replace("{network}", networkLabel);
  }
  if (custom) {
    return custom;
  }
  if (["cashier", "web", "h5", "external"].includes(mode)) {
    return t("commerce.recharge.secureExternalCashier");
  }
  return provider
    ? t("commerce.recharge.providerCashier").replace("{provider}", String(pay.provider))
    : t("commerce.recharge.secureOnlinePayment");
}

function coinOf(rule: WalletRule) {
  if (String(selectedPay.value?.id || "") === "paypal") {
    return firstText(rule.coin_paypal, rule.coin, "0");
  }
  return firstText(rule.coin, "0");
}

function payIcon(pay: WalletPayMethod) {
  const remote = absolutizeUrl(String(pay.thumb || ""));
  if (remote) {
    return remote;
  }
  const icons: Record<string, string> = {
    ali: "/static/icons/payment-alipay.svg",
    wx: "/static/icons/payment-wechat.svg",
    paypal: "/static/icons/payment-paypal.svg",
    usdt: "/static/icons/payment-usdt.svg",
    bank: "/static/icons/payment-bank.svg"
  };
  return icons[String(pay.id || "").toLowerCase()] || "/static/native/me_wallet.png";
}

function currentUID() {
  return String(getSession().uid || "");
}

function selectPay(index: number) {
  const previousCurrency = selectedPay.value?.fiat_currency;
  selectedPayIndex.value = index;
  if (selectedPay.value?.fiat_currency !== previousCurrency || (selectedRuleIndex.value === -1 && !supportsCustom.value)) selectedRuleIndex.value = 0;
}

function openPaymentUrl(url: string, title = "") {
  if (openPaymentCashier(url, title || t("commerce.recharge.payment"))) {
    return true;
  }
  uni.showModal({
    title: t("commerce.recharge.invalidPaymentLink"),
    content: t("commerce.recharge.invalidPaymentLinkDescription"),
    showCancel: false,
    confirmColor: "#ff5878"
  });
  return false;
}

async function load() {
  if (!requireLogin()) {
    return;
  }
  const uid = currentUID();
  const requestSequence = ++walletRequestSequence;
  if (walletUID.value !== uid) {
    wallet.value = undefined;
    walletUID.value = "";
  }
  loading.value = true;
  try {
    const nextWallet = await getWalletBalance();
    if (currentUID() !== uid || requestSequence !== walletRequestSequence) {
      return;
    }
    wallet.value = nextWallet;
    walletUID.value = uid;
    selectedPayIndex.value = Math.min(
      selectedPayIndex.value,
      Math.max(0, parseList(nextWallet?.paylist).length - 1)
    );
    selectedRuleIndex.value = Math.min(selectedRuleIndex.value, Math.max(0, rules.value.length - 1));
  } catch (error: any) {
    if (currentUID() === uid && requestSequence === walletRequestSequence) {
      uni.showToast({ title: error?.message || t("commerce.recharge.configLoadFailed"), icon: "none" });
    }
  } finally {
    if (requestSequence === walletRequestSequence) {
      loading.value = false;
    }
  }
}

function mergedPendingOrder(order: RechargeOrder, stored: PendingPayment): RechargeOrder {
  return {
    ...order,
    order_no: firstText(order.order_no, order.orderid, stored.orderNo),
    payment_url: firstText(rechargePaymentUrl(order), stored.paymentUrl),
    provider_trade_id: firstText(
      order.provider_trade_id,
      order.provider_order_no,
      stored.providerTradeId
    ),
    status: firstText(order.status, stored.status, "0"),
    expires_at: firstText(order.expires_at, stored.expiresAt),
    channel: firstText(order.channel, stored.channel),
    bank_stage: firstText(order.bank_stage, stored.bankStage)
  };
}

function localizedRechargeStatus(order: RechargeOrder) {
  if (Number(order.status) === 6) return t("commerce.cancelPayment.done");
  const provided = firstText(order.status_text);
  const knownProvided = ["订单已创建", "等待支付", "已到账", "支付失败", "已关闭", "已退款", "未知状态"];
  if (provided && !knownProvided.includes(provided)) return provided;
  const statusKey = ({
    0: "created",
    1: "waiting",
    2: "received",
    3: "failed",
    4: "closed",
    5: "refunded"
  } as Record<number, string>)[Number(order.status)];
  return statusKey
    ? t(`commerce.recharge.status.${statusKey}`)
    : t("commerce.recharge.status.unknown");
}

async function checkPendingOrder(silent = true) {
  const uid = currentUID();
  const requestSequence = ++pendingRequestSequence;
  clearForeignPendingPayments(uid);
  const stored = readPendingPayment(uid);
  pending.value = stored;
  if (!stored) {
    checkingPending.value = false;
    return;
  }
  checkingPending.value = true;
  try {
    const result = await getRechargeOrderStatus(stored.orderNo);
    if (currentUID() !== uid || requestSequence !== pendingRequestSequence) {
      return;
    }
    if (!result) {
      throw new Error(t("commerce.recharge.orderMissing"));
    }
    const order = mergedPendingOrder(result, stored);
    if (rechargeIsPaid(order)) {
      clearPendingPayment(uid);
      pending.value = undefined;
      await load();
      uni.showToast({ title: t("commerce.recharge.received"), icon: "success" });
      return;
    }
    if (rechargeIsTerminal(order) || rechargeIsExpired(order)) {
      clearPendingPayment(uid);
      pending.value = undefined;
      if (!silent) {
        uni.showToast({
          title: rechargeIsExpired(order) ? t("commerce.recharge.orderExpired") : localizedRechargeStatus(order),
          icon: "none"
        });
      }
      return;
    }
    pending.value = savePendingPayment(uid, order);
    if (!silent) {
      uni.showToast({ title: localizedRechargeStatus(order), icon: "none" });
    }
  } catch (error: any) {
    if (!silent && currentUID() === uid && requestSequence === pendingRequestSequence) {
      uni.showToast({ title: error?.message || t("commerce.recharge.statusCheckFailed"), icon: "none" });
    }
  } finally {
    if (requestSequence === pendingRequestSequence) {
      checkingPending.value = false;
    }
  }
}

async function charge() {
  if (!requireLogin()) {
    return;
  }
  if (noAvailablePayment.value) {
    uni.showToast({ title: t("commerce.recharge.noPaymentMethods"), icon: "none" });
    return;
  }
  const rule = selectedRule.value;
  const pay = selectedPay.value;
  if (!canTapCharge.value || !rule || !pay) {
    return;
  }
  // Malformed or disabled catalog entries must stop before trace lookup,
  // local storage writes, or any payment-order request. Production never
  // presents fake payment methods or non-ordering preview tiers.
  if (!paymentAvailable(pay) || (!customSelected.value && !ruleAvailable(rule))) {
    uni.showToast({ title: t("commerce.recharge.invalidConfiguration"), icon: "none" });
    return;
  }
  const uid = currentUID();
  const productId = customSelected.value ? `custom:${rule.money}` : String(rule.id || "");
  const payId = String(pay.id || "");
  const previousAttempt = readPaymentCreateAttempt(uid);
  const clientTraceId =
    previousAttempt?.productId === productId && previousAttempt.payId === payId
      ? previousAttempt.traceId
      : createPaymentTraceId();
  savePaymentCreateAttempt({
    uid,
    productId,
    payId,
    traceId: clientTraceId,
    createdAt: previousAttempt?.traceId === clientTraceId
      ? previousAttempt.createdAt
      : Date.now()
  });
  submitting.value = true;
  try {
    const result = await createCoinOrder(
      rule,
      pay,
      clientTraceId
    );
    if (currentUID() !== uid) {
      throw new Error(t("commerce.recharge.accountChanged"));
    }
    if (!result) {
      throw new Error(t("commerce.recharge.noOrderReturned"));
    }
    const order: RechargeOrder = {
      ...result,
      client_trace_id: firstText(result.client_trace_id, clientTraceId)
    };
    const saved = savePendingPayment(uid, order);
    if (!saved) {
      throw new Error(t("commerce.recharge.invalidOrderNumber"));
    }
    clearPaymentCreateAttempt(uid, clientTraceId);
    pending.value = saved;
    if (rechargeIsPaid(order)) {
      clearPendingPayment(uid);
      pending.value = undefined;
      await load();
      uni.showToast({ title: t("commerce.recharge.received"), icon: "success" });
      return;
    }
    if (rechargeIsTerminal(order) || rechargeIsExpired(order)) {
      clearPendingPayment(uid);
      pending.value = undefined;
      throw new Error(
        rechargeIsExpired(order) ? t("commerce.recharge.expiredRetry") : localizedRechargeStatus(order)
      );
    }
    if (String(order.channel || "").toLowerCase() === "bank") {
      uni.navigateTo({
        url: `/pages/wallet/bank-transfer?order_no=${encodeURIComponent(firstText(order.order_no, order.orderid))}`
      });
      return;
    }
    const paymentUrl = normalizePaymentUrl(rechargePaymentUrl(order));
    if (paymentUrl && openPaymentUrl(paymentUrl, pay.name || t("commerce.recharge.payment"))) {
      return;
    }
    uni.showModal({
      title: t("commerce.recharge.paymentUnavailable"),
      content: t("commerce.recharge.paymentUnavailableDescription"),
      showCancel: false,
      confirmColor: "#ff5878"
    });
  } catch (error: any) {
    if (error?.code === 409) {
      clearPaymentCreateAttempt(uid, clientTraceId);
      void load();
    }
    uni.showToast({ title: error?.message || t("commerce.recharge.createOrderFailed"), icon: "none" });
  } finally {
    submitting.value = false;
  }
}

function resumePendingPayment() {
  const uid = currentUID();
  const stored = pending.value;
  if (stored?.uid === uid && stored.channel === "bank") {
    uni.navigateTo({
      url: `/pages/wallet/bank-transfer?order_no=${encodeURIComponent(stored.orderNo)}`
    });
    return;
  }
  if (!stored || stored.uid !== uid || !openPaymentUrl(stored.paymentUrl, t("commerce.recharge.payment"))) {
    void checkPendingOrder(false);
  }
}

async function refreshAll() {
  await Promise.all([load(), checkPendingOrder(false)]);
  uni.stopPullDownRefresh();
}

function openAgreement() {
  uni.navigateTo({ url: "/pages/detail/index?type=recharge_agreement" });
}

function openChargeDetail() {
  uni.navigateTo({ url: "/pages/wallet/detail?type=charge" });
}

function resetAccountState() {
  walletRequestSequence += 1;
  pendingRequestSequence += 1;
  wallet.value = undefined;
  walletUID.value = "";
  pending.value = undefined;
  loading.value = false;
  checkingPending.value = false;
  selectedRuleIndex.value = 0;
  customInput.value = "";
  selectedPayIndex.value = 0;
}

const stopSessionChange = onSessionChange(() => {
  // Clear account-bound data immediately, including while this page is hidden.
  resetAccountState();
});

onBeforeUnmount(() => {
  stopSessionChange();
});

onShow(() => {
  uni.setNavigationBarTitle({ title: t("commerce.recharge.navigationTitle") });
  const uid = currentUID();
  if (walletUID.value !== uid) {
    resetAccountState();
  }
  if (!requireLogin()) {
    return;
  }
  clearForeignPendingPayments(uid);
  pending.value = readPendingPayment(uid);
  void Promise.all([load(), checkPendingOrder(true)]);
});

onPullDownRefresh(() => {
  void refreshAll();
});
</script>

<style scoped>
.recharge-page {
  background: var(--bg);
}

.balance-card {
  display: flex;
  justify-content: space-between;
  min-height: 190rpx;
  padding: 30rpx;
  border-radius: 22rpx;
  color: #fff;
  background: linear-gradient(135deg, var(--brand) 0%, #ff8a4d 100%);
  box-shadow: 0 14rpx 34rpx rgba(255, 88, 120, 0.22);
}

.label {
  display: block;
  font-size: 24rpx;
  opacity: 0.88;
}

.coin {
  display: block;
  margin-top: 22rpx;
  font-size: 56rpx;
  font-weight: 900;
  line-height: 1;
}

.balance-side {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  justify-content: space-between;
  font-size: 24rpx;
}

.balance-side button,
.section-head button {
  display: flex !important;
  min-width: 116rpx;
  height: 52rpx;
  align-items: center !important;
  justify-content: center !important;
  border-radius: 26rpx;
  color: var(--brand);
  font-size: 23rpx;
  font-weight: 800;
  line-height: 1 !important;
  text-align: center !important;
  background: #fff;
}

.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 38rpx 2rpx 20rpx;
}
.section-title,
.section-head-start {
  display: inline-flex !important;
  align-items: center !important;
  justify-content: center !important;
  font-size: 26rpx;
  font-weight: bold;
  line-height: 1.2;
  text-align: center !important;
}

.agreement-button {
  display: inline-flex !important;
  min-width: 126rpx !important;
  align-items: center !important;
  justify-content: center !important;
  border-color: #d8eee6 !important;
  color: #0a8f66 !important;
  text-align: center !important;
}

.section-head button {
  border: 1rpx solid #f1d7de;
  color: var(--brand);
}

.rule-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16rpx;
}

.rule-card {
  position: relative;
  display: flex !important;
  flex-direction: column !important;
  min-height: 148rpx;
  align-items: center !important;
  justify-content: center !important;
  padding: 24rpx 12rpx;
  border: 2rpx solid #edf0f5;
  border-radius: 18rpx;
  text-align: center !important;
  background: #fff;
}

.custom-input {
  width: 100%;
  height: 56rpx;
  color: var(--ink);
  font-size: 32rpx;
  font-weight: 700;
  text-align: center;
}

.custom-hint {
  margin-top: 14rpx;
  color: var(--ink);
  font-size: 24rpx;
}

.rule-card.active {
  border-color: var(--brand);
  background: #fff5f7;
}

.rule-coin {
  display: block;
  color: var(--ink);
  font-size: 27rpx;
  font-weight: 900;
  text-align: center !important;
}

.rule-money {
  display: block;
  margin-top: 18rpx;
  color: var(--brand);
  font-size: 25rpx;
  font-weight: 900;
  text-align: center !important;
}

.give {
  position: absolute;
  top: -1rpx;
  right: -1rpx;
  display: inline-flex !important;
  min-width: 72rpx;
  height: 34rpx;
  padding: 0 10rpx;
  align-items: center !important;
  justify-content: center !important;
  border-radius: 0 16rpx 0 16rpx;
  color: #fff;
  font-size: 19rpx;
  line-height: 1 !important;
  text-align: center !important;
  background: #8b5cf6;
}

.pay-head {
  margin-top: 42rpx;
}

.pay-list {
  overflow: hidden;
  border: 1rpx solid #e9edf4;
  border-radius: 18rpx;
  background: #fff;
}

.pay-row {
  position: relative;
  display: flex !important;
  align-items: center !important;
  justify-content: center !important;
  min-height: 112rpx;
  padding: 20rpx 24rpx;
  border-bottom: 1rpx solid #f0f2f6;
  text-align: center !important;
}

.pay-row:last-child {
  border-bottom: 0;
}

.pay-row.active .radio {
  border-color: var(--brand);
  background: var(--brand);
  box-shadow: inset 0 0 0 8rpx #fff;
}

.pay-icon {
  width: 58rpx;
  height: 58rpx;
  margin-right: 18rpx;
}

.pay-main {
  display: flex !important;
  flex: 0 1 auto;
  flex-direction: column !important;
  min-width: 0;
  align-items: center !important;
  justify-content: center !important;
  text-align: center !important;
}

.pay-name {
  display: flex !important;
  align-items: center !important;
  justify-content: center !important;
  color: var(--ink);
  font-size: 28rpx;
  font-weight: 900;
  line-height: 1.2 !important;
  text-align: center !important;
}

.pay-description {
  display: flex !important;
  align-items: center !important;
  justify-content: center !important;
  margin-top: 10rpx;
  color: var(--ink-3);
  font-size: 23rpx;
  line-height: 1.2 !important;
  text-align: center !important;
}

.pay-preview-tag {
  display: inline-flex !important;
  min-width: 88rpx;
  height: 36rpx;
  margin-top: 12rpx;
  padding: 0 12rpx;
  align-items: center !important;
  justify-content: center !important;
  border-radius: 18rpx;
  color: #9a6700;
  font-size: 20rpx;
  font-weight: 800;
  line-height: 1 !important;
  text-align: center !important;
  background: #fff4ce;
}

.radio {
  position: absolute;
  right: 24rpx;
  width: 36rpx;
  height: 36rpx;
  border: 3rpx solid #cbd2df;
  border-radius: 50%;
}

.pay-empty {
  padding: 36rpx;
  border-radius: 18rpx;
  color: var(--ink-3);
  font-size: 25rpx;
  text-align: center;
  background: #fff;
}

.charge-action {
  position: relative;
  margin-top: 48rpx;
}

.charge-button {
  margin-top: 0;
}

.charge-button-feedback {
  position: absolute;
  z-index: 2;
  top: 0;
  right: 0;
  bottom: 0;
  left: 0;
}

.pending-card {
  display: flex;
  min-height: 112rpx;
  align-items: center;
  justify-content: space-between;
  gap: 20rpx;
  padding: 22rpx 24rpx;
  margin-top: 20rpx;
  border: 1rpx solid #e9edf4;
  border-radius: 18rpx;
  background: #fff;
}

.pending-copy {
  min-width: 0;
}

.pending-title,
.pending-number {
  display: block;
}

.pending-title {
  color: var(--ink);
  font-size: 25rpx;
  font-weight: 900;
}

.pending-number {
  margin-top: 9rpx;
  overflow: hidden;
  color: var(--ink-3);
  font-size: 21rpx;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pending-actions {
  flex-wrap: wrap;
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  justify-content: center;
  gap: 12rpx;
}

.pending-continue-button,
.pending-refresh-button {
  display: inline-flex !important;
  flex: 0 0 auto;
  min-width: 126rpx;
  height: 58rpx;
  padding: 0 16rpx;
  align-items: center !important;
  justify-content: center !important;
  border: 1rpx solid #f1d7de;
  border-radius: 29rpx;
  color: var(--brand);
  font-size: 23rpx;
  font-weight: 800;
  line-height: 1 !important;
  text-align: center !important;
  background: #fff5f7;
}

.pending-continue-button {
  border-color: #ccecdf;
  color: #087b59;
  background: #effbf7;
}

.pending-continue-button[disabled],
.pending-refresh-button[disabled] {
  opacity: 0.5;
}
</style>
