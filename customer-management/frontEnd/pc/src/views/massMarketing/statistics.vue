<template>
  <div>
    <CardGroup :data="cardData" isCardWrap />

    <RequestChartTable
      type="lineChart"
      :params="{ svipGroupId: id }"
      :request="api.getDataTrend"
      :legend="['客户投诉数', '待处理投诉', '已处理投诉']"
      :dealDataFun="dealDataTrend" />
  </div>
</template>

<script setup lang="ts">
import * as api from './api'
import { useComplaintCards, dealDataTrend } from '../statistics'

const { id, cardData } = useComplaintCards(api.getStatistic)
</script>
