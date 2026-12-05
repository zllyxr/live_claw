<template>
  <label class="password-field">
    <text class="field-label">{{ label }}</text>
    <input class="input" type="text" password :value="modelValue" :disabled="disabled"
      :maxlength="-1" :aria-label="label" :aria-invalid="tooLong" :autocomplete="autocomplete"
      autocapitalize="off" :spellcheck="false" @input="onInput" />
    <text v-if="tooLong" class="length-error" role="alert">{{ t("commerce.withdraw.passwordLength") }}</text>
  </label>
</template>

<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "@/i18n";
import { transactionPasswordMax } from "@/utils/transactionPassword";

const props = withDefaults(defineProps<{
  modelValue: string;
  label: string;
  disabled?: boolean;
  autocomplete?: "new-password" | "off";
}>(), { autocomplete: "off" });
const emit = defineEmits<{ (event: "update:modelValue", value: string): void }>();
const { t } = useI18n();
const tooLong = computed(() => Array.from(props.modelValue).length > transactionPasswordMax);

function onInput(event: Event) {
  emit("update:modelValue", (event as CustomEvent<{ value: string }>).detail.value);
}
</script>

<style scoped>
.password-field { display: block; margin-top: 24rpx; }
.field-label { display: block; margin-bottom: 12rpx; font-size: 26rpx; color: var(--ink); }
.input { width: 100%; box-sizing: border-box; }
.length-error { display: block; margin-top: 8rpx; font-size: 24rpx; color: var(--danger, #ad283a); }
</style>
