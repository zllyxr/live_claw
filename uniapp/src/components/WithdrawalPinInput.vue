<template>
  <label class="pin-field">
    <text class="pin-label">{{ label }}</text>
    <view class="pin-control">
      <view class="pin-cells" aria-hidden="true">
        <view v-for="i in 6" :key="i" class="pin-cell"
          :class="{ current: focused && i === Math.min(modelValue.length + 1, 6) }">
          <view v-if="i <= modelValue.length" class="pin-dot" />
        </view>
      </view>
      <input class="pin-input" type="text" password inputmode="numeric" :maxlength="6"
        :value="modelValue" :aria-label="label" :disabled="disabled" autocomplete="off"
        @input="inputDigits" @focus="focused = true" @blur="focused = false" />
    </view>
  </label>
</template>

<script setup lang="ts">
import { ref } from "vue";

defineProps<{ modelValue: string; label: string; disabled?: boolean }>();
const emit = defineEmits<{ (event: "update:modelValue", value: string): void }>();
const focused = ref(false);

function inputDigits(event: Event) {
  const { detail } = event as CustomEvent<{ value: string }>;
  const digits = detail.value.replace(/[^0-9]/g, "").slice(0, 6);
  emit("update:modelValue", digits);
  return digits;
}
</script>

<style scoped>
.pin-field { display: block; margin-top: 24rpx; }
.pin-label { display: block; margin-bottom: 12rpx; font-size: 26rpx; color: var(--ink); }
.pin-control { position: relative; max-width: 600rpx; }
.pin-cells { display: grid; grid-template-columns: repeat(6, minmax(0, 1fr)); gap: 12rpx; }
.pin-cell { display: flex; align-items: center; justify-content: center; aspect-ratio: 1;
  width: 100%; box-sizing: border-box; border: 2rpx solid #cbd1dc; border-radius: 12rpx; background: #fff; }
.pin-cell.current { border-color: var(--brand); box-shadow: 0 0 0 2rpx var(--brand); }
.pin-dot { width: 16rpx; height: 16rpx; border-radius: 50%; background: var(--ink); }
.pin-input { position: absolute; inset: 0; width: 100%; height: 100%; opacity: 0; }
</style>
