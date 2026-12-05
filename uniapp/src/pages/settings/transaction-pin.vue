<template>
  <view class="safe-page">
    <view v-if="hasPin === null" class="status card">
      <button v-if="loadFailed" class="retry" @tap="loadStatus">{{ t("commerce.withdraw.pinStatusRetry") }}</button>
      <text v-else>{{ t("misc.common.loading") }}</text>
    </view>
    <view v-else class="form card">
      <TransactionPasswordInput v-if="hasPin" v-model="oldPin" :disabled="saving" :label="t('commerce.withdraw.oldPin')" />
      <label v-else class="login-proof">
        <text>{{ t("commerce.withdraw.loginProof") }}</text>
        <input v-model="loginPassword" class="input" password :disabled="saving" autocomplete="current-password" />
      </label>
      <TransactionPasswordInput v-model="newPin" autocomplete="new-password" :disabled="saving" :label="t('commerce.withdraw.newPin')" />
      <TransactionPasswordInput v-model="confirmPin" autocomplete="new-password" :disabled="saving" :label="t('commerce.withdraw.confirmPin')" />
      <button class="primary-button submit" :disabled="!canSave" @tap="save">
        {{ t(saving ? "commerce.common.saving" : "commerce.withdraw.savePin") }}
      </button>
    </view>
  </view>
</template>

<script setup lang="ts">
import { computed, ref } from "vue";
import { onHide, onShow } from "@dcloudio/uni-app";
import { getProfit, setWithdrawPin } from "@/api/services";
import { validTransactionPassword } from "@/utils/transactionPassword";
import TransactionPasswordInput from "@/components/TransactionPasswordInput.vue";
import { useI18n } from "@/i18n";
import { requireLogin } from "@/utils/session";

const { t } = useI18n();
const hasPin = ref<boolean | null>(null);
const loadFailed = ref(false);
const loginPassword = ref("");
const oldPin = ref("");
const newPin = ref("");
const confirmPin = ref("");
const saving = ref(false);
const canSave = computed(() => !saving.value && hasPin.value !== null &&
  (hasPin.value ? validTransactionPassword(oldPin.value) : loginPassword.value.length > 0) &&
  validTransactionPassword(newPin.value) && validTransactionPassword(confirmPin.value));

function clearInputs() {
  loginPassword.value = oldPin.value = newPin.value = confirmPin.value = "";
}

async function loadStatus() {
  hasPin.value = null;
  loadFailed.value = false;
  try {
    const data = await getProfit();
    if (typeof data?.has_withdraw_pin === "boolean") {
      hasPin.value = data.has_withdraw_pin;
    } else {
      loadFailed.value = true;
    }
  } catch {
    loadFailed.value = true;
  }
}

async function save() {
  if (!canSave.value) return;
  if (newPin.value !== confirmPin.value) {
    confirmPin.value = "";
    uni.showToast({ title: t("commerce.withdraw.pinMismatch"), icon: "none" });
    return;
  }
  saving.value = true;
  try {
    await setWithdrawPin(newPin.value, hasPin.value ? { old_pin: oldPin.value } : { login_password: loginPassword.value });
    hasPin.value = true;
    if (getCurrentPages().length > 1 && getCurrentPages().slice(-1)[0]?.route === "pages/settings/transaction-pin") {
      uni.navigateBack({ success: () => uni.showToast({ title: t("commerce.withdraw.pinSaved"), icon: "none" }) });
    } else {
      uni.showToast({ title: t("commerce.withdraw.pinSaved"), icon: "none" });
    }
  } catch (error: any) {
    uni.showToast({ title: error?.message || t("commerce.common.saveFailed"), icon: "none" });
    await loadStatus();
  } finally {
    clearInputs();
    saving.value = false;
  }
}

onShow(() => {
  uni.setNavigationBarTitle({ title: t("commerce.withdraw.pinTitle") });
  if (requireLogin()) void loadStatus();
});
onHide(clearInputs);
</script>

<style scoped>
.form, .status { padding: 28rpx; }
.login-proof { display: block; color: var(--ink); font-size: 26rpx; }
.login-proof .input { margin-top: 12rpx; }
.submit { width: 100%; margin-top: 32rpx; }
.retry { color: var(--brand); background: transparent; font-size: 27rpx; }
</style>
