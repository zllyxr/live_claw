<template>
  <view class="video-page">
    <view class="video-header">
      <view class="video-width">
        <view class="video-top">
          <text class="video-heading">{{ t("tab.video") }}</text>
          <view class="video-search">
            <image class="search-icon" src="/static/native/home_hot_search_dark.png" mode="aspectFit" />
            <input
              v-model="keyword"
              class="search-input"
              confirm-type="search"
              :maxlength="80"
              :placeholder="t('catalog.search')"
              placeholder-class="search-placeholder"
              @confirm="applySearch"
            />
            <view v-if="keyword" class="search-clear" :aria-label="t('catalog.clear')" @tap="clearSearch">×</view>
          </view>
        </view>
        <scroll-view
          class="category-strip" scroll-x :show-scrollbar="false"
          :scroll-into-view="'category-' + (selected || 'all')" scroll-with-animation
        >
          <view class="category-row">
            <view
              v-for="category in categories" :id="'category-' + (category.id || 'all')"
              :key="category.id" class="category" :class="{ chosen: category.id === selected }"
              @tap="selectCategory(category.id)"
            >
              <text>{{ category.name }}</text>
              <view v-if="category.id === selected" class="category-mark" />
            </view>
          </view>
        </scroll-view>
      </view>
    </view>

    <view class="video-width">
      <view v-if="items.length" class="waterfall">
        <view v-for="(column, index) in columns" :key="index" class="waterfall-column">
          <view v-for="item in column" :key="item.id" class="video-card">
            <view class="clip" :style="{ paddingTop: (item.ratio * 100) + '%' }">
              <video
                v-if="playing === item.id"
                :id="'clip-' + item.id" class="clip-player"
                :src="absolutizeUrl(item.video_url)" :poster="absolutizeUrl(item.cover_url)"
                object-fit="contain" controls autoplay playsinline
                @ended="stopVideo(item.id)" @error="playbackFailed(item.id)"
              />
              <view
                v-else class="clip-poster" :aria-label="t('catalog.play') + ' ' + item.title"
                @tap="playVideo(item.id)"
              >
                <image class="clip-image" :src="absolutizeUrl(item.cover_url)" mode="aspectFill" lazy-load />
                <view class="clip-fade" />
                <view class="clip-time"><view class="play-icon" />{{ item.duration }}</view>
              </view>
            </view>
            <view class="caption-row" @tap="playVideo(item.id)">
              <text class="caption">{{ item.title }}</text>
              <text v-if="playing === item.id" class="close-video" :aria-label="t('catalog.close')">×</text>
            </view>
          </view>
        </view>
      </view>
      <view v-else-if="loading" class="waterfall" :aria-label="t('catalog.loading')">
        <view v-for="i in columnCount" :key="i" class="waterfall-column">
          <view v-for="j in 3" :key="j" class="video-card placeholder">
            <view class="clip" :style="{paddingTop: (i + j) % 2 ? '84%' : '134%'}" />
            <view class="placeholder-caption" />
          </view>
        </view>
      </view>
      <view v-else class="catalog-empty">
        <view class="empty-art">
          <view class="empty-screen"><view class="play-icon" /></view>
          <view class="star star-one" /><view class="star star-two" />
        </view>
        <text class="empty-title">{{ t(failed ? "catalog.failed" : search ? "catalog.noMatch" : "catalog.empty") }}</text>
        <text v-if="!search && !failed" class="empty-hint">{{ t("catalog.emptyHint") }}</text>
        <view v-if="failed || search" class="catalog-retry" @tap="failed ? reload() : clearSearch()">
          {{ t(failed ? "catalog.retry" : "catalog.clear") }}
        </view>
      </view>
      <view v-if="items.length" class="catalog-footer">
        <text v-if="failed" class="catalog-retry" @tap="loadMore">{{ t("catalog.retry") }}</text>
        <text v-else-if="loading">{{ t("catalog.loading") }}</text>
        <text v-else-if="!cursor">{{ t("catalog.end") }}</text>
      </view>
    </view>
  </view>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { onHide, onPullDownRefresh, onReachBottom, onResize, onShow, onUnload } from "@dcloudio/uni-app";
import { getVideoCatalog } from "@/api/services";
import type { CatalogVideo, VideoCategory } from "@/types/api";
import { useI18n } from "@/i18n";
import { absolutizeUrl } from "@/utils/url";
import { videoColumns } from "@/utils/videoWaterfall";

const { t } = useI18n();
const categoryList = ref<VideoCategory[]>([]);
const categories = computed(() => [{ id: "", name: t("catalog.all") }, ...categoryList.value]);
const selected = ref("");
const keyword = ref("");
const search = ref("");
const items = ref<CatalogVideo[]>([]);
const cursor = ref("");
const loading = ref(false);
const failed = ref(false);
const playing = ref("");
const width = ref(uni.getSystemInfoSync().windowWidth);
const columnCount = computed(() => width.value >= 1040 ? 4 : width.value >= 740 ? 3 : 2);
const columns = computed(() => videoColumns(items.value, columnCount.value, width.value));
let revision = 0;
let debounce: ReturnType<typeof setTimeout> | undefined;

function stopVideo(id = playing.value) {
  if (!id || playing.value !== id) return;
  uni.createVideoContext("clip-" + id).pause();
  playing.value = "";
}

function playVideo(id: string) {
  const closing = playing.value === id;
  stopVideo();
  if (closing) return;
  playing.value = id;
  void nextTick(() => {
    if (playing.value === id) uni.createVideoContext("clip-" + id).play();
  });
}

function playbackFailed(id: string) {
  if (id !== playing.value) return;
  stopVideo(id);
  uni.showToast({ title: t("catalog.failed"), icon: "none" });
}

async function load(reset: boolean) {
  if (!reset && (loading.value || !cursor.value)) return;
  const token = ++revision;
  if (reset) {
    stopVideo();
    cursor.value = "";
    items.value = [];
    uni.pageScrollTo({ scrollTop: 0, duration: 0 });
  }
  loading.value = true;
  failed.value = false;
  try {
    const data = await getVideoCatalog(selected.value, cursor.value, search.value);
    if (token !== revision) return;
    if (!data || !Array.isArray(data.items)) throw new Error("Invalid video feed");
    if (reset) {
      categoryList.value = data.categories || [];
      if (selected.value && !categoryList.value.some(c => c.id === selected.value)) {
        selected.value = "";
        reload();
        return;
      }
    }
    const seen = new Set(items.value.map(item => item.id));
    for (const item of data.items) {
      if (!seen.has(item.id)) {
        items.value.push(item);
        seen.add(item.id);
      }
    }
    cursor.value = data.next_cursor || "";
    if (cursor.value && data.items.length) fillViewport(token);
  } catch {
    if (token === revision) failed.value = true;
  } finally {
    if (token === revision) {
      loading.value = false;
      if (reset) uni.stopPullDownRefresh();
    }
  }
}

function reload() {
  clearTimeout(debounce);
  search.value = keyword.value.trim();
  void load(true);
}

function loadMore() { void load(false); }

// Wide clips on a tall screen can fit a whole page without a scroll event.
function fillViewport(token: number) {
  void nextTick(() => {
    if (token !== revision || !cursor.value || loading.value || failed.value) return;
    uni.createSelectorQuery().select(".catalog-footer").boundingClientRect().exec(rects => {
      const footer = rects?.[0];
      if (token === revision && footer && footer.top <= uni.getSystemInfoSync().windowHeight) loadMore();
    });
  });
}

function selectCategory(id: string) {
  if (id === selected.value) return;
  selected.value = id;
  reload();
}

function applySearch() {
  clearTimeout(debounce);
  if (keyword.value.trim() !== search.value || failed.value) reload();
}

function clearSearch() {
  keyword.value = "";
  applySearch();
}

watch(keyword, () => {
  clearTimeout(debounce);
  if (keyword.value.trim() !== search.value) debounce = setTimeout(applySearch, 350);
});

function leavePage() {
  ++revision;
  clearTimeout(debounce);
  loading.value = false;
  stopVideo();
}

onResize(event => {
  width.value = event.size?.windowWidth || uni.getSystemInfoSync().windowWidth;
  fillViewport(revision);
});
onShow(reload);
onHide(leavePage);
onUnload(leavePage);
onPullDownRefresh(reload);
onReachBottom(loadMore);
</script>

<style scoped>
.video-page {
  min-height: 100vh;
  background: var(--bg);
  padding-bottom: calc(34px + env(safe-area-inset-bottom));
}
.video-width { width: 100%; max-width: 1240px; margin: 0 auto; padding: 0 12px; }
.video-header {
  position: sticky;
  top: 0;
  z-index: 5;
  background: var(--surface);
  padding-top: var(--status-bar-height);
  border-bottom: 1px solid var(--line);
}
.video-top { display: flex; align-items: center; gap: 24px; padding: 14px 4px 6px; }
.video-heading { font-size: 23px; line-height: 34px; font-weight: 800; color: var(--ink); }
.video-search {
  display: flex; align-items: center; height: 34px; min-width: 0; flex: 1;
  margin-left: auto; max-width: 380px; border-radius: 18px; padding: 0 12px;
  background: var(--bg); color: var(--ink-2);
}
.search-icon { width: 15px; height: 15px; margin-right: 7px; opacity: .67; }
.search-input { flex: 1; min-width: 0; font-size: 13px; height: 100%; }
.search-clear, .close-video { padding: 0 3px 0 9px; color: var(--ink-2); font-size: 18px; line-height: 32px; }
.category-strip { white-space: nowrap; }
.category-row { display: inline-flex; gap: 23px; padding: 0 5px; }
.category { color: var(--ink-2); font-size: 15px; position: relative; padding: 10px 0 13px; }
.category.chosen { color: var(--ink); font-weight: 750; }
.category-mark {
  position: absolute; left: 50%; bottom: 4px; width: 21px; height: 4px;
  transform: translateX(-50%); background: var(--grad-brand); border-radius: 4px;
}
.waterfall { display: flex; align-items: flex-start; gap: 10px; padding-top: 12px; }
.waterfall-column { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 12px; }
.video-card {
  width: 100%; border-radius: 13px; overflow: hidden; background: var(--surface);
  box-shadow: 0 2px 8px rgba(26,28,44,.045);
}
.clip { position: relative; width: 100%; height: 0; background: #e9ebf1; }
.clip-poster, .clip-image, .clip-player, .clip-fade { position: absolute; inset: 0; width: 100%; height: 100%; }
.clip-player { background: #0c0d12; }
.clip-poster, .caption-row, .category, .catalog-retry, .search-clear { cursor: pointer; }
.clip-fade { background: linear-gradient(transparent 64%, rgba(6,8,15,.49)); }
.clip-time {
  position: absolute; left: 10px; bottom: 8px; font-size: 12px; font-weight: 600;
  color: #fff; display: flex; align-items: center; gap: 5px; text-shadow: 0 1px 3px #16162780;
}
.play-icon { width: 0; height: 0; border: 5px solid transparent; border-left: 8px solid currentColor; border-right: 0; }
.caption-row { display: flex; height: 41px; padding: 0 11px; align-items: center; }
.caption {
  flex: 1; min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis;
  font-size: 14px; font-weight: 600; line-height: 20px; color: var(--ink);
}
.catalog-footer { display: flex; justify-content: center; min-height: 44px; align-items: center; color: var(--ink-3); font-size: 12px; }
.catalog-retry { color: var(--brand-deep); font-size: 14px; padding: 10px 16px; }
.catalog-empty { min-height: 58vh; display: flex; flex-direction: column; justify-content: center; align-items: center; }
.empty-art {
  position: relative; display: flex; justify-content: center; align-items: center; width: 148px; height: 120px;
  background: radial-gradient(ellipse, #ffdee7, transparent 70%); margin-bottom: 12px;
}
.empty-screen {
  width: 92px; height: 65px; border: 2px solid white; border-radius: 18px;
  background: linear-gradient(150deg, #fff8fa, #ffd9e4); color: white;
  display: flex; justify-content: center; align-items: center;
  transform: rotate(6deg); box-shadow: 0 9px 21px #ee76912b;
}
.empty-screen::before {
  content: ""; position: absolute; inset: -9px 5px 5px -9px; border: 1.5px solid #e2d4f7;
  border-radius: 17px; transform: rotate(-14deg); z-index: -1;
}
.empty-screen .play-icon { border-width: 12px 0 12px 19px; margin-left: 5px; color: #ff6d89; }
.star { position: absolute; background: #ff9eae; transform: rotate(45deg); border-radius: 2px; }
.star-one { right: 8px; top: 22px; width: 9px; height: 9px; }
.star-two { bottom: 17px; left: 11px; width: 7px; height: 7px; background: #bfa2f1; }
.empty-title { font-size: 17px; color: var(--ink); font-weight: 700; }
.empty-hint { font-size: 13px; color: var(--ink-3); margin-top: 8px; }
.placeholder { animation: loading 1.35s ease-in-out infinite alternate; }
.placeholder-caption { height: 12px; width: 62%; border-radius: 6px; background: #e9ebf1; margin: 14px; }
@keyframes loading { to { opacity: .5; } }
@media (min-width: 740px) {
  .waterfall, .waterfall-column { gap: 18px; }
  .video-width { padding: 0 22px; }
  .video-top { padding-top: 22px; }
  .caption-row { height: 48px; padding: 0 15px; }
  .caption { font-size: 15px; }
}
</style>
