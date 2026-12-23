(function () {
  "use strict";

  const MiB = 1024 * 1024;

  // Only the selected clip is decoded. Convert both a chosen image and a video
  // frame to the same small, orientation-correct JPEG for the mobile feed.
  function makeCover(source) {
    const width = source.videoWidth || source.naturalWidth;
    const height = source.videoHeight || source.naturalHeight;
    if (!width || !height) throw new Error("画面还未加载完成，请稍后再试");
    const scale = Math.min(1, 960 / Math.max(width, height));
    const canvas = document.createElement("canvas");
    canvas.width = Math.max(1, Math.round(width * scale));
    canvas.height = Math.max(1, Math.round(height * scale));
    canvas.getContext("2d").drawImage(source, 0, 0, canvas.width, canvas.height);
    return new Promise((resolve, reject) => canvas.toBlob(blob => {
      if (!blob || blob.size > 1.5 * MiB) reject(new Error("封面生成失败，请选择其他图像"));
      else resolve(blob);
    }, "image/jpeg", 0.88));
  }

  function postVideo(url, csrf, data, onProgress) {
    return new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open("POST", url);
      xhr.setRequestHeader("X-CSRF-Token", csrf);
      xhr.responseType = "json";
      xhr.upload.onprogress = event => {
        if (event.lengthComputable) onProgress(Math.floor(event.loaded * 100 / event.total));
      };
      xhr.timeout = 600000;
      xhr.ontimeout = xhr.onerror = xhr.onabort = () => reject(new Error("连接中断，请先刷新列表确认保存结果"));
      xhr.onload = () => {
        if (xhr.status === 200 && xhr.response?.code === 0) return resolve();
        reject(new Error(xhr.response?.message || (xhr.status === 413 ?
          "文件太大，视频需小于等于 50 MiB" : "保存失败，请刷新后重试")));
      };
      xhr.send(data);
    });
  }

  window.openCatalogVideoEditor = function ({
    layer, row, url, categories, categoryID, uploadKey, csrfToken, esc, saved
  }) {
    const selected = row?.category_id || categoryID || categories.find(c => c.status)?.id || categories[0].id;
    const choices = categories.map(c => '<option value="' + esc(c.id) + '"' + (c.id === selected ? " selected" : "") +
      '>' + esc(c.name) + (c.status ? "" : "（已停用）") + '</option>').join("");
    const html = '<form class="modal-form video-editor">' +
      '<div class="video-editor-grid"><section><video controls playsinline preload="metadata" aria-label="视频预览"></video>' +
      '<label>' + (row ? "替换视频（留空保留原视频）" : "选择视频") +
      '<input type="file" name="video" accept="video/mp4,.mp4"' + (row ? "" : " required") + '>' +
      '<small class="form-help">H.264 编码 MP4，最多 50 MiB</small></label></section>' +
      '<section><label>小标题<input name="title" required maxlength="80" placeholder="显示在视频下方，最多 80 个字" value="' + esc(row?.title || "") + '"></label>' +
      '<label>视频分类<select name="category_id" required>' + choices + '</select></label>' +
      '<div class="form-grid"><label>排序（较大优先）<input name="sort_order" type="number" min="-2147483648" max="2147483647" required step="1" value="' +
      esc(row?.sort_order ?? 0) + '"></label><label>状态<select name="status"><option value="0">下架</option>' +
      '<option value="1"' + (row?.status ? " selected" : "") + '>上架</option></select></label></div>' +
      '<div class="video-cover-editor"><img alt="封面预览" hidden><div><button type="button" class="layui-btn layui-btn-sm layui-btn-primary" data-capture>用当前画面做封面</button>' +
      '<label>自定义封面<input type="file" name="picture" accept="image/jpeg,image/png,image/webp"></label></div></div>' +
      '<small class="form-help">选视频后自动截封面，也可暂停在喜欢的画面截取，或上传图片。</small></section></div>' +
      '<progress max="100" value="0" hidden></progress><div role="status" aria-live="polite"></div></form>';

    let form, video, preview, objectURL, coverURL, cover, uploading = false, creatingCover = false;
    let coverVersion = 0, autoCapture = false;
    const revoke = value => { if (value) URL.revokeObjectURL(value); };
    function report(message, error = false) {
      const element = form.querySelector('[role="status"]');
      element.classList.toggle("video-editor-error", error);
      element.textContent = message;
    }
    async function updateCover(file) {
      const version = ++coverVersion;
      creatingCover = true;
      autoCapture = false;
      let sourceURL;
      try {
        let source = video;
        if (file) {
          if (!["image/jpeg","image/png","image/webp"].includes(file.type) || file.size > 10 * MiB) {
            throw new Error("请选择 10 MiB 以内的 JPG、PNG 或 WebP 图片");
          }
          source = new Image();
          sourceURL = URL.createObjectURL(file);
          source.src = sourceURL;
          await source.decode();
        } else {
          if (video.readyState < 2) throw new Error("请先选择视频并等待画面加载");
          form.elements.picture.value = "";
        }
        const result = await makeCover(source);
        if (version !== coverVersion) return;
        cover = result;
        revoke(coverURL);
        coverURL = URL.createObjectURL(result);
        preview.src = coverURL;
        preview.hidden = false;
        report(file ? "已选择自定义封面" : "已从视频截取封面");
      } catch (err) {
        if (version !== coverVersion) return;
        form.elements.picture.value = "";
        report(err.message || "无法读取封面，请重新选择", true);
      } finally {
        revoke(sourceURL);
        if (version === coverVersion) creatingCover = false;
      }
    }

    function mount(root) {
      form = root.querySelector(".video-editor");
      video = form.querySelector("video");
      preview = form.querySelector(".video-cover-editor img");
      const fields = form.elements;
      form.onsubmit = e => e.preventDefault();
      if (row) {
        video.src = row.video_url;
        video.poster = preview.src = row.cover_url;
        preview.hidden = false;
      }
      fields.video.onchange = () => {
        ++coverVersion;
        creatingCover = autoCapture = false;
        video.pause();
        revoke(objectURL);
        revoke(coverURL);
        cover = objectURL = coverURL = undefined;
        preview.hidden = true;
        fields.picture.value = "";
        video.removeAttribute("src");
        video.removeAttribute("poster");
        video.load();
        const file = fields.video.files[0];
        if (!file || !/\.mp4$/i.test(file.name) || file.size > 50 * MiB || !file.size) {
          fields.video.value = "";
          if (row) {
            video.src = row.video_url;
            video.poster = preview.src = row.cover_url;
            preview.hidden = false;
          }
          report(file ? "请选择 50 MiB 以内的 MP4 文件" : "", Boolean(file));
          return;
        }
        if (!fields.title.value.trim()) fields.title.value = file.name.replace(/\.mp4$/i, "").slice(0, 80);
        objectURL = URL.createObjectURL(file);
        autoCapture = true;
        video.preload = "auto";
        video.src = objectURL;
        report("正在生成封面…");
      };
      video.onloadeddata = () => {
        if (!autoCapture || video.currentSrc !== objectURL) return;
        const at = Math.min(1, video.duration * 0.12);
        if (at > 0.04 && Number.isFinite(at)) video.currentTime = at;
        else void updateCover();
      };
      video.onseeked = () => {
        if (autoCapture && video.currentSrc === objectURL) void updateCover();
      };
      video.onerror = () => {
        if (video.getAttribute("src")) {
          autoCapture = false;
          report("无法预览此视频，请检查文件或换成 H.264 编码 MP4", true);
        }
      };
      form.querySelector("[data-capture]").onclick = () => { video.pause(); void updateCover(); };
      fields.picture.onchange = () => {
        const file = fields.picture.files[0];
        if (file) void updateCover(file);
      };
    }

    async function save(index) {
      if (uploading || !form.reportValidity()) return;
      const fields = form.elements;
      const file = fields.video.files[0];
      if (!fields.title.value.trim()) return report("请填写小标题", true);
      if (creatingCover) return report("封面正在处理，请稍候", true);
      if (file && !cover) return report("请等待封面生成，或手动上传封面", true);
      if (fields.status.value === "1" && !categories.find(c => c.id === fields.category_id.value)?.status &&
          !(row?.status === 1 && row.category_id === fields.category_id.value)) {
        return report("请先启用分类，或将视频保存为下架状态", true);
      }
      const data = new FormData();
      for (const name of ["title","category_id","sort_order","status"]) data.set(name,fields[name].value.trim());
      if (row) data.set("version", String(row.version));
      else data.set("upload_key", uploadKey);
      if (file) data.set("video", file);
      if (cover) data.set("cover", cover, "cover.jpg");
      video.pause();
      const progress = form.querySelector("progress");
      uploading = true;
      progress.hidden = false;
      progress.value = 0;
      form.setAttribute("aria-busy", "true");
      Array.from(fields).forEach(field => { field.disabled = true; });
      report("正在保存…");
      try {
        await postVideo(url, csrfToken(), data, percent => {
          progress.value = percent;
          report(percent >= 100 ? "正在保存视频和封面…" : "正在上传 " + percent + "%");
        });
      } catch (err) {
        progress.hidden = true;
        report(err.message, true);
        return;
      } finally {
        uploading = false;
        form.removeAttribute("aria-busy");
        Array.from(fields).forEach(field => { field.disabled = false; });
      }
      layer.close(index);
      await saved();
    }
    layer.open({
      type: 1, title: row ? "编辑视频" : "上传视频",
      area: [Math.min(760, window.innerWidth - 24) + "px", "auto"],
      content: html, btn: [row ? "保存" : "上传并保存", "取消"],
      success: el => mount(el[0] || el), yes: save,
      cancel: () => !uploading, btn2: () => !uploading,
      end: () => {
        ++coverVersion;
        if (video) video.pause();
        revoke(objectURL);
        revoke(coverURL);
      }
    });
  };
})();
