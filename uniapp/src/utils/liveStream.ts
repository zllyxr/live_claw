import { t } from "@/i18n";

export interface ResolvedLiveStream {
  src: string;
  page?: string;
  status?: string;
  reason?: string;
}

const PLAYABLE_PATTERN = /^(rtmp:\/\/|https?:\/\/).*(\.m3u8|\.flv|\.mp4)(\?|#|$)/i;

export function deepDecode(value: unknown) {
  let text = String(value || "").trim();
  for (let index = 0; index < 4; index += 1) {
    try {
      const next = decodeURIComponent(text);
      if (next === text) {
        break;
      }
      text = next;
    } catch {
      break;
    }
  }
  return text.replace(/\\\//g, "/");
}

export function isPlayableLiveUrl(value: string) {
  return PLAYABLE_PATTERN.test(value);
}

export async function resolveLiveStream(raw: unknown): Promise<ResolvedLiveStream> {
  const source = deepDecode(raw);
  if (!source) {
    return { src: "", reason: t("live.streamUnavailable") };
  }
  if (isPlayableLiveUrl(source)) {
    return { src: source };
  }
  return { src: "", reason: t("core.directStreamNotReady") };
}

export function isStripchatPlayer(value: string): boolean {
  try {
    const url = new URL(value);
    return url.origin === "https://creative.rmhfrtnd.com" && url.pathname === "/widgets/Player" &&
      !url.username && !url.password && url.searchParams.get("strict") === "1" &&
      /^[a-z0-9_-]{3,128}$/i.test(url.searchParams.get("modelName") || "");
  } catch {
    return false;
  }
}
