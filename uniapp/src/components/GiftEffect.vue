<template>
  <view class="gift-effect" :gift-payload="effect" :change:gift-payload="renderer.play" />
</template>

<script>
// @ts-nocheck -- the canvas and player live in uni-app's renderjs view layer.
export default {
  props: { effect: Object },
  emits: ["finished"],
  methods: {
    finish(result) { this.$emit("finished", result); }
  }
};
</script>

<script module="renderer" lang="renderjs">
import SVGA from "svgaplayerweb";

export default {
  methods: {
    play(effect, previous, owner, instance) {
      this.resetPlayer();
      if (!effect || !effect.url) return;
      const order = effect.order;
      this.activeOrder = order;
      const finish = failed => {
        if (this.activeOrder !== order) return;
        this.resetPlayer();
        owner.callMethod("finish", { order, failed });
      };
      const host = (instance && instance.$el) || this.$el;
      if (!host) { finish(true); return; }
      const container = document.createElement("div");
      container.style.cssText = "width:100%;height:100%;overflow:hidden";
      host.appendChild(container);
      this.container = container;
      this.watchdog = setTimeout(() => finish(true), 30000);
      try {
        new SVGA.Parser().load(effect.url, movie => {
          if (this.activeOrder !== order) return;
          try {
            clearTimeout(this.watchdog);
            const player = new SVGA.Player(container);
            this.player = player;
            player.loops = 1;
            player.setContentMode("AspectFit");
            player.setVideoItem(movie);
            player.onFinished(() => finish(false));
            this.watchdog = setTimeout(() => finish(true), 5000 + Math.ceil(movie.frames / movie.FPS * 1000));
            player.startAnimation();
          } catch (_) { finish(true); }
        }, () => finish(true));
      } catch (_) { finish(true); }
    },
    resetPlayer() {
      this.activeOrder = "";
      clearTimeout(this.watchdog);
      if (this.player) this.player.stopAnimation();
      if (this.container && this.container.parentNode) this.container.parentNode.removeChild(this.container);
      this.player = this.container = undefined;
    }
  },
  beforeUnmount() { this.resetPlayer(); },
  beforeDestroy() { this.resetPlayer(); }
};
</script>

<style scoped>
.gift-effect {
  position: fixed;
  inset: 0;
  z-index: 45;
  pointer-events: none;
  overflow: hidden;
}
</style>
