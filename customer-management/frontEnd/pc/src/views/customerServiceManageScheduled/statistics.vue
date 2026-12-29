<template>
  <div>
    <el-form :model="query" ref="queryForm" inline class="searchForm">
      <el-form-item label="客服名称" prop="kfName">
        <el-select v-model="query.kfName" clearable filterable remote :remote-method="searchNames"
          @visible-change="(open: boolean) => open && searchNames('')">
          <el-option v-for="name in names" :key="name" :label="name" :value="name" />
        </el-select>
      </el-form-item>
      <el-form-item label="统计日期" prop="dateRange">
        <el-date-picker
          clearable
          v-model="query.dateRange"
          value-format="YYYY-MM-DD"
          type="daterange"
          range-separator="至"
          v-bind="pickerOptions"
          start-placeholder="开始日期"
          end-placeholder="结束日期"></el-date-picker>
      </el-form-item>
      <SearchResetButton @search="search" @reset="reset" type="icon"></SearchResetButton>
    </el-form>

    <CardGroup v-loading="loading" :data="cardData" isCardWrap style="grid: auto/repeat(4, 1fr)" />

    <RequestChartTable
      type="lineChart"
      :params="{ svipGroupId: id }"
      ref="chart"
      :request="getDataTrend"
      :legend="['访问客户数', '咨询客户数', '接待客户数', '回复客户数']"
      :dealDataFun="dealDataTrend" />
  </div>
</template>

<script setup lang="ts">
import * as api from './api'
import { useServiceStatistics, dealDataTrend } from '../serviceStatistics'
import { pickerOptions } from '@/utils/index'

const { id, query, names, searchNames, chart, getDataTrend, loading, cardData, search, reset } = useServiceStatistics(api)
</script>
