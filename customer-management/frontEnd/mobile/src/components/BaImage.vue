<script setup lang="ts">
import { showImagePreview } from 'vant'

defineProps({
  src: String,
  isPreview: { type: Boolean, default: true },
})
</script>

<template>
  <van-image
    class="BaImage"
    :src="src"
    @click="src && isPreview && showImagePreview({ images: [src], closeable: true })"></van-image>
</template>

<style lang="scss" scoped></style>
