import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, test } from 'node:test'
import { fileURLToPath, pathToFileURL } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { build } from 'vite'

const root = fileURLToPath(new URL('../', import.meta.url))
const outDir = await mkdtemp(join(tmpdir(), 'pc-charts-'))
after(() => rm(outDir, { recursive: true, force: true }))

// Bundle the actual components, theme and renderer. Only replace the browser's
// canvas container with ECharts' server-side SVG target at the requested size.
await build({
  root, configFile: false, logLevel: 'error',
  resolve: { alias: { '@': join(root, 'src') } },
  plugins: [vue(), {
    name: 'chart-svg-test', enforce: 'pre',
    resolveId(id, importer) {
      if (id === join(root, 'chart-tests')) return '\0chart-tests'
      if (id === 'echarts' && importer?.includes('.vue')) return '\0chart-target'
    },
    load(id) {
      if (id === '\0chart-tests') return `
        export { default as ChartLine } from '@/components/ChartLine.vue'
        export { default as ChartBar } from '@/components/ChartBar.vue'
      `
      if (id === '\0chart-target') return `
        import { init as render } from 'echarts'
        export function init(size, theme) {
          return render(null, theme, { ...size, renderer: 'svg', ssr: true })
        }
      `
    },
  }],
  build: {
    outDir, minify: false,
    lib: { entry: 'chart-tests', formats: ['es'], fileName: () => 'charts.mjs' },
  },
})
const { ChartLine, ChartBar } = await import(pathToFileURL(join(outDir, 'charts.mjs')))
const xData = ['星期一', '02-21', '三', '超长说明需要换行的统计文本', '六']
const legend = ['咨询数量', '新增客户']
const series = [[0, 1, 2, 3, 9], [1, 2, 3, 4, 5]]

// Exact reference coordinates and SVG counts measured with ECharts 5.6.0.
const cases = [
  ["ChartLine", 960, 360, [50.239999999999995, 40, 880.96, 280], [[138.336, 320], [314.528, 292], [490.72, 264], [666.912, 236], [843.104, 208]], [1, 31, 11, 0], [49.760000000000005, 40, 865.9199999999998, 283]],
  ["ChartLine", 375, 260, [32.69, 40, 331.06, 180], [[65.79599999999999, 220], [132.008, 202], [198.22, 184], [264.432, 166], [330.644, 148]], [1, 30, 10, 0], [32.21, 40, 316.02000000000004, 183]],
  ["ChartLine", 720, 300, [43.04, 40, 655.3599999999999, 220], [[108.576, 260], [239.648, 238], [370.72, 216], [501.79200000000003, 194], [632.8639999999999, 172]], [1, 31, 11, 0], [42.56, 40, 640.3199999999999, 223]],
  ["ChartBar", 960, 360, [41.44, 20, 898.56, 280], [[131.296, 300], [311.008, 272], [490.71999999999997, 244], [670.432, 216], [850.144, 188]], [1, 31, 11, 0], [41.44, 20, 882.56, 283]],
  ["ChartBar", 375, 260, [41.44, 20, 313.56, 180], [[72.79599999999999, 200], [135.508, 182], [198.22, 164], [260.932, 146], [323.644, 128]], [1, 30, 10, 0], [41.44, 20, 297.56, 183]],
  ["ChartBar", 720, 300, [41.44, 20, 658.56, 220], [[107.29599999999999, 240], [239.00799999999998, 218], [370.71999999999997, 196], [502.43199999999996, 174], [634.144, 152]], [1, 31, 11, 0], [41.44, 20, 642.56, 223]],
  ["BarStacked", 960, 360, [41.44, 20, 898.56, 280], [[131.296, 300], [311.008, 281.3333333333333], [490.71999999999997, 262.66666666666663], [670.432, 244], [850.144, 225.33333333333331]], [1, 31, 11, 0], [41.44, 20, 882.56, 283]],
  ["BarStacked", 375, 260, [41.44, 20, 313.56, 180], [[72.79599999999999, 200], [135.508, 188], [198.22, 176], [260.932, 164], [323.644, 152]], [1, 30, 10, 0], [41.44, 20, 297.56, 183]],
  ["BarStacked", 720, 300, [41.44, 20, 658.56, 220], [[107.29599999999999, 240], [239.00799999999998, 225.33333333333334], [370.71999999999997, 210.66666666666666], [502.43199999999996, 196], [634.144, 181.33333333333334]], [1, 31, 11, 0], [41.44, 20, 642.56, 223]],
  ["BarHorizontal", 960, 360, [184, 20, 756, 280], [[184, 272], [259.6, 216], [335.20000000000005, 160], [410.79999999999995, 104], [486.40000000000003, 48]], [1, 33, 13, 0], [184, 20, 740, 283]],
  ["BarHorizontal", 375, 260, [184, 20, 171, 180], [[184, 182], [201.1, 146], [218.2, 110], [235.3, 74], [252.4, 38]], [1, 33, 13, 0], [184, 20, 155, 183]],
  ["BarHorizontal", 720, 300, [184, 20, 516, 220], [[184, 218], [235.6, 174], [287.2, 130], [338.79999999999995, 86], [390.4, 42]], [1, 33, 13, 0], [184, 20, 500, 223]],
]

function bounds(chart) {
  const rect = chart.getModel().getComponent('grid').coordinateSystem.getRect()
  return [rect.x, rect.y, rect.width, rect.height]
}

for (const [name, width, height, grid, points, shape, resized] of cases) {
  test(name + ' ' + width + '×' + height + ' 保留原图表布局、数据和图例切换', t => {
    const component = name === 'ChartLine' ? ChartLine : ChartBar
    const state = { $refs: { chart: { width, height } }, xData, legend, series, stack: name === 'BarStacked' }
    if (name === 'BarHorizontal') state.option = { xAxis: [{ type: 'value' }], yAxis: [{ type: 'category', data: xData }] }
    const observer = globalThis.ResizeObserver
    globalThis.ResizeObserver = class { observe() {} }
    t.after(() => {
      if (observer === undefined) delete globalThis.ResizeObserver
      else globalThis.ResizeObserver = observer
      state.myChart?.dispose()
    })
    component.methods.drawChart.call(state)
    const chart = state.myChart
    const option = chart.getOption()
    assert.equal(option.gradientColor[0], '#f6efa6')
    assert.deepEqual(option.series.map(item => item.data), series)
    assert.deepEqual(option.legend[0].data, legend)
    assert.equal(option.tooltip[0].trigger, 'axis')
    assert.deepEqual(bounds(chart), grid)
    assert.deepEqual(xData.map((_, i) => chart.convertToPixel({ seriesIndex: 0 }, [i, i])), points)
    const svg = chart.renderToSVGString()
    assert.deepEqual(['rect', 'path', 'text', 'circle'].map(tag => svg.split('<' + tag).length - 1), shape)
    const selections = []
    chart.on('legendselectchanged', event => selections.push({ ...event.selected }))
    for (let i = 0; i < 2; i++) chart.dispatchAction({ type: 'legendToggleSelect', name: legend[0] })
    assert.deepEqual(selections, [{ 咨询数量: false, 新增客户: true }, { 咨询数量: true, 新增客户: true }])
    chart.resize({ width: width - 16, height: height + 3 })
    assert.deepEqual(bounds(chart), resized)
  })
}
