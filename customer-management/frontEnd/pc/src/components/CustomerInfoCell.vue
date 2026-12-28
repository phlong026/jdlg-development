<!-- 客户 头像、名称、姓名信息组合单元 -->
<script lang="ts">
import { defineComponent, type PropType } from 'vue'
import type { Id } from '@/utils/http'

type Customer = {
  addUserId?: Id
  externalUserid?: Id
  avatar?: string
  customerName?: string
  gender?: number | string
  type?: number | string
}

export default defineComponent({
  props: {
    data: { type: Object as PropType<Customer>, default: () => ({}) },
  },
  components: {},
  data() {
    return {
      genders: { 1: 'man', 2: 'woman' } as Record<string, string>,
      sources: { 1: '@微信', 2: '@企业微信' } as Record<string, string>,
    }
  },
  computed: {},
  watch: {},
  created() {},
  mounted() {},
  methods: {},
})
</script>

<template>
  <div
    class="CustomerInfoCell"
    @click="
      data.addUserId &&
        $router.push({
          name: 'customerDetail',
          query: { externalUserid: data.externalUserid, userId: data.addUserId },
        })
    ">
    <el-image class="avatar" v-if="data.avatar" :src="data.avatar" fit="fill"></el-image>
    <svg-icon v-else icon="user" class="avatar" />

    <div class="ml10">
      <p class="blod">{{ data.customerName }}</p>
      <el-icon-Avatar :class="['el-icon-Avatar', genders[data.gender ?? '']]" />
      <span :style="{ color: data.type === 1 ? '#4bde03' : '#f9a90b' }">
        {{ sources[data.type ?? ''] }}
      </span>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.CustomerInfoCell {
  display: flex;
  align-items: center;
  cursor: pointer;
  text-align: left;
}
.avatar {
  width: 56px;
  height: 56px;
  color: var(--font-black-9);
  flex: none;
  border-radius: var(--border-radius-big);
}
.el-icon-Avatar {
  font-size: 16px;
  // margin-left: 4px;
  color: var(--font-black-6);
  &.man {
    color: #13a2e8;
  }
  &.woman {
    color: #f753b2;
  }
}
</style>
