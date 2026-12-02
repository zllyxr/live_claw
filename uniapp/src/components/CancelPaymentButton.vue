<template>
  <button v-if="canCancelRecharge(order)" class="cancel-payment" :disabled="busy || disabled" @tap="cancel">
    {{ t("commerce.cancelPayment.action") }}
  </button>
</template>

<script setup lang="ts">
import { ref } from "vue";
import { cancelRechargeOrder } from "@/api/services";
import { useI18n } from "@/i18n";
import type { RechargeOrder } from "@/types/api";
import { canCancelRecharge, clearPendingPayment, rechargeOrderNo } from "@/utils/payment";
import { getSession } from "@/utils/session";

const props = defineProps<{ order?: RechargeOrder; disabled?: boolean }>();
const emit = defineEmits<{ cancelled: [orderNo: string]; refresh: [] }>();
const { t } = useI18n();
const busy = ref(false);

async function cancel() {
  if (busy.value || props.disabled || !canCancelRecharge(props.order)) return;
  const orderNo = rechargeOrderNo(props.order);
  const uid = String(getSession().uid);
  busy.value = true;
  try {
    const confirmed = await new Promise<boolean>((resolve) => uni.showModal({
      title: t("commerce.cancelPayment.action"),
      content: t("commerce.cancelPayment.confirm", { order: orderNo }),
      confirmText: t("commerce.cancelPayment.confirmButton"),
      cancelText: t("commerce.cancelPayment.keep"),
      success: (result) => resolve(result.confirm),
      fail: () => resolve(false)
    }));
    if (!confirmed || uid !== String(getSession().uid) || orderNo !== rechargeOrderNo(props.order)) return;
    await cancelRechargeOrder(orderNo);
    if (uid !== String(getSession().uid)) return;
    clearPendingPayment(uid, orderNo);
    emit("cancelled", orderNo);
    uni.showToast({ title: t("commerce.cancelPayment.done"), icon: "success" });
  } catch (err: any) {
    if (uid === String(getSession().uid)) {
      uni.showToast({ title: err?.message || t("commerce.common.operationFailed"), icon: "none" });
      emit("refresh");
    }
  } finally {
    busy.value = false;
  }
}
</script>

<style scoped>
.cancel-payment {
  flex-shrink: 0;
  margin: 0;
  padding: 0 22rpx;
  min-height: 66rpx;
  line-height: 66rpx;
  font-size: 24rpx;
  color: #863c47;
  background: #fff3f4;
  border-radius: 14rpx;
}
.cancel-payment::after { border: none; }
</style>
