<script setup lang="ts">
import { ref } from 'vue'
import { getList, save, type SeaCustomer } from './api'

defineOptions({ name: 'CustomerSeaList' })

defineProps({
  type: {
    type: String,
    default: '0', // 当前状态(0:待添加；1:待通过;2:已通过)
  },
})

const emit = defineEmits<{ change: [total: number]; refresh: [] }>()
const loadListRef = ref<{ getList(page: number): void }>()

function reportTotal({ total }: { total: number }) {
  emit('change', total)
}

async function add(item: SeaCustomer) {
  if (!item.phoneNumber) {
    return $sdk.msgError('客户手机号不能为空')
  }
  await $sdk.copyText(item.phoneNumber)
  $sdk.loading()
  try {
    await save({ id: item.id, currentState: 1 })
    if (item.currentState == 0) {
      loadListRef.value?.getList(1)
      emit('refresh')
    }
  } catch {
    $sdk.closeMsg()
    return
  }
  if (navigator.userAgent.includes('Mobile') && window.ww?.navigateToAddCustomer) {
    // 跳转到添加客户页面
    window.ww.navigateToAddCustomer()
  } else {
    $sdk.msgSuccess('复制成功，请前往手机端添加客户')
  }
}
defineExpose({ loadListRef })
</script>

<template>
  <PullRefreshScrollLoadList
    ref="loadListRef"
    :request="getList"
    :params="{ currentState: $props.type }"
    :dealDataFun="reportTotal">
    <template #item="{ item }">
      <div class="h-[60px] bgWhite pad20 flex justify-between items-center border-t border-(--BorderBlack10)">
        <div class="w-[40%] flex-none truncate">
          {{ item.phoneNumber || '-' }}
        </div>
        <div class="flex-auto truncate">
          {{ item.customerName || '-' }}
        </div>
        <div class="--Color" @click="add(item)" v-if="item.currentState != 2">复制</div>
      </div>
    </template>
  </PullRefreshScrollLoadList>
</template>

<style lang="less" scoped></style>
