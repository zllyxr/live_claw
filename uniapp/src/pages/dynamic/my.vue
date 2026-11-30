<template>
  <view class="safe-page my-dynamic-page">
    <view class="top-row header">
      <view>
        <text class="title-xl">{{ t("social.dynamicMy.title") }}</text>
      </view>
      <view class="pill-button" @tap="goPublish">{{ t("social.dynamicMy.publish") }}</view>
    </view>

    <view v-if="items.length" class="feed">
      <view v-for="item in items" :key="String(item.id || item.dynamicid)" class="feed-card card" @tap="openDetail(item)">
        <text v-if="item.title" class="content">{{ item.title }}</text>
        <view v-if="Number(item.type) === ACTIVE_TYPES.video" class="video-preview">
          <image v-if="item.video_thumb" class="video-cover" :src="absolutizeUrl(String(item.video_thumb))" mode="aspectFill" />
          <text class="video-play">▶ {{ t("social.common.video") }}</text>
        </view>
        <view v-else-if="imageList(item).length" class="image-grid">
          <image v-for="image in imageList(item)" :key="image" class="feed-image" :src="image" mode="aspectFill" />
        </view>
        <view v-if="item.voice" class="voice-row">
          <text>{{ t("social.common.voice") }} {{ item.length || 0 }}s</text>
        </view>
        <view class="meta-row">
          <text>{{ item.datetime || "" }}</text>
          <text>{{ t("social.common.likesShort") }} {{ item.likes || 0 }}</text>
          <text>{{ t("social.common.commentsShort") }} {{ item.comments || 0 }}</text>
        </view>
      </view>
    </view>
    <view v-else-if="loadError" class="load-error" @tap="load(true)">{{ loadError }} · {{ t("social.dynamicMy.retry") }}</view>
    <EmptyState
      v-else
      :title="loading ? t('social.dynamicMy.loading') : t('social.dynamicMy.empty')"
      :description="loading ? '' : t('social.dynamicMy.emptyDescription')"
    />
  </view>
</template>

<script setup lang="ts">
import { ref } from "vue";
import { ACTIVE_TYPES } from "@/constants/config";
import { onPullDownRefresh, onReachBottom, onShow } from "@dcloudio/uni-app";
import EmptyState from "@/components/EmptyState.vue";
import { getUserDynamics } from "@/api/services";
import type { DynamicItem } from "@/types/api";
import { absolutizeUrl } from "@/utils/url";
import { getSession, requireLogin } from "@/utils/session";
import { useI18n } from "@/i18n";

const { t } = useI18n();

const items = ref<DynamicItem[]>([]);
let nextPage = 1;
let owner = "";
let requestNumber = 0;
const loadError = ref("");
const loading = ref(false);
const finished = ref(false);

function dynamicId(item: DynamicItem) {
  return String(item.id || item.dynamicid || "");
}

function imageList(item: DynamicItem) {
  return String(item.thumb || "")
    .split(";")
    .map((image) => absolutizeUrl(image))
    .filter(Boolean);
}

async function load(reset = false) {
  const uid = getSession().uid;
  if (uid !== owner) {
    owner = uid;
    requestNumber++;
    items.value = [];
    loading.value = false;
    finished.value = false;
    nextPage = 1;
    loadError.value = "";
  }
  if (!requireLogin() || (!reset && (loading.value || finished.value))) {
    uni.stopPullDownRefresh();
    return;
  }
  const request = ++requestNumber;
  const page = reset ? 1 : nextPage;
  loading.value = true;
  loadError.value = "";
  try {
    const list = await getUserDynamics(uid, page);
    if (request !== requestNumber || uid !== getSession().uid) return;
    const seen = new Set((reset ? [] : items.value).map(dynamicId));
    const fresh = list.filter((item) => {
      const id = dynamicId(item);
      if (!id || seen.has(id)) return false;
      seen.add(id);
      return true;
    });
    items.value = reset ? fresh : [...items.value, ...fresh];
    finished.value = list.length === 0;
    nextPage = page + 1;
  } catch (error: any) {
    if (request !== requestNumber || uid !== getSession().uid) return;
    loadError.value = error?.message || t("social.common.dynamicLoadFailed");
    if (items.value.length) uni.showToast({ title: loadError.value, icon: "none" });
  } finally {
    if (request === requestNumber) {
      loading.value = false;
      uni.stopPullDownRefresh();
    }
  }
}

function openDetail(item: DynamicItem) {
  const id = dynamicId(item);
  if (id) {
    uni.navigateTo({ url: `/pages/dynamic/detail?id=${encodeURIComponent(id)}` });
  }
}

function goPublish() {
  if (requireLogin()) {
    uni.navigateTo({ url: "/pages/dynamic/publish" });
  }
}

onShow(() => {
  uni.setNavigationBarTitle({ title: t("social.dynamicMy.title") });
  void load(true);
});

onPullDownRefresh(() => {
  void load(true);
});

onReachBottom(() => {
  void load(false);
});
</script>

<style scoped>
.header {
  margin-bottom: 24rpx;
}

.load-error {
  padding: 40rpx 24rpx;
  text-align: center;
  color: var(--ink-2);
}

.feed-card {
  display: block;
  width: 100%;
  padding: 24rpx;
  margin-bottom: 18rpx;
  text-align: left;
}

.content {
  display: block;
  color: #323845;
  font-size: 29rpx;
  line-height: 1.55;
}

.image-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8rpx;
  margin-top: 18rpx;
}

.feed-image {
  width: 100%;
  height: 208rpx;
  border-radius: 10rpx;
  background: #f1f2f6;
}

.video-preview {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  height: 230rpx;
  margin-top: 18rpx;
  overflow: hidden;
  border-radius: 10rpx;
  background: #222735;
}

.video-cover {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
}

.video-play {
  position: relative;
  padding: 8rpx 20rpx;
  border-radius: 22rpx;
  color: #fff;
  background: rgba(0, 0, 0, .56);
}

.voice-row {
  display: inline-flex;
  align-items: center;
  height: 64rpx;
  padding: 0 24rpx;
  margin-top: 18rpx;
  border-radius: 32rpx;
  color: var(--brand);
  font-size: 25rpx;
  background: #fff2f5;
}

.meta-row {
  display: flex;
  flex-wrap: wrap;
  gap: 20rpx;
  margin-top: 20rpx;
  padding-top: 18rpx;
  border-top: 1rpx solid #f0f2f6;
  color: var(--ink-3);
  font-size: 24rpx;
}
</style>
