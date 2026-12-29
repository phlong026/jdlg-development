import type { ECharts } from 'echarts'
import { shallowRef } from 'vue'

export function chartState() {
  return {
    myChart: shallowRef<ECharts>(),
    chartElement: shallowRef<HTMLElement>(),
    chartResize: shallowRef<ResizeObserver>(),
  }
}

type ChartHost = { myChart?: ECharts; chartElement?: HTMLElement; chartResize?: ResizeObserver }

export function releaseChart(host: ChartHost) {
  host.chartResize?.disconnect()
  host.myChart?.dispose()
  host.chartResize = undefined
  host.myChart = undefined
  host.chartElement = undefined
}

// 同一容器只初始化一次。切换到空数据会替换 DOM，旧画布和监听需要一起释放。
export function chartFor(host: ChartHost, element: HTMLElement, init: typeof import('echarts').init) {
  if (host.myChart && host.chartElement === element) return host.myChart
  releaseChart(host)
  const chart = init(element, 'v5')
  host.chartElement = element
  host.myChart = chart
  host.chartResize = new ResizeObserver(() => {
    if (host.myChart === chart) chart.resize()
  })
  host.chartResize.observe(element)
  return chart
}
