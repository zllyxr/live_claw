import type { CatalogVideo } from "@/types/api";

export type VideoCard = CatalogVideo & { ratio: number; duration: string };

export function videoColumns(items: CatalogVideo[], count: number, viewport: number) {
  const columns = Array.from({ length: count }, () => [] as VideoCard[]);
  const heights = columns.map(() => 0);
  // Match .video-width, .waterfall, .caption-row and the row gap.
  const wide = viewport >= 740;
  const width = (Math.min(viewport, 1240) - (wide ? 44 : 24) - (count - 1) * (wide ? 18 : 10)) / count;
  for (const video of items) {
    // Use the actual track dimensions before loading any images. The fixed
    // one-line caption and gutter contribute the same height in each column.
    const ratio = Math.min(1.8, Math.max(0.55, video.height / video.width || 1));
    const column = heights.indexOf(Math.min(...heights));
    const seconds = Math.ceil(video.duration_ms / 1000);
    const duration = `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
    columns[column]!.push({ ...video, ratio, duration });
    heights[column] = heights[column]! + width * ratio + (wide ? 66 : 53);
  }
  return columns;
}
