<template>
  <view v-if="level || verified" class="profile-badges">
    <image v-if="level" class="level-medal" :src="vipSrc" :aria-label="'VIP ' + level"
      mode="aspectFit" @error="failedVip = customVip" />
    <image v-if="verified" class="official-badge" :src="officialSrc" aria-label="官方认证"
      mode="aspectFit" @error="failedOfficial = customOfficial" />
  </view>
</template>

<script setup lang="ts">
import { computed, ref } from "vue";
import type { UserProfile } from "@/types/api";
import { absolutizeUrl, localAssetUrl } from "@/utils/url";

const props = defineProps<{ profile?: UserProfile }>();
const level = computed(() => {
  const value = Number(props.profile?.vip_level);
  return Number.isInteger(value) && value >= 1 && value <= 18 ? value : 0;
});
const verified = computed(() => Number(props.profile?.official_verified) === 1);
const failedVip = ref("");
const failedOfficial = ref("");
const customVip = computed(() => absolutizeUrl(props.profile?.vip_icon));
const customOfficial = computed(() => absolutizeUrl(props.profile?.official_icon));
const vipSrc = computed(() => customVip.value && customVip.value !== failedVip.value
  ? customVip.value : localAssetUrl("static/profile-badges/vip-" + level.value + ".png"));
const officialSrc = computed(() => customOfficial.value && customOfficial.value !== failedOfficial.value
  ? customOfficial.value : localAssetUrl("static/profile-badges/official.png"));
</script>

<style scoped>
.profile-badges { display: flex; align-items: center; gap: 6rpx; flex-shrink: 0; }
.level-medal { width: 96rpx; height: 38rpx; }
.official-badge { width: 34rpx; height: 34rpx; }
</style>
