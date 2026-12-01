"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.estimateRange = estimateRange;
exports.createV3Input = createV3Input;
// 取自四户原报价的计费面积与总额，只用于面积参考区间。
function estimateRange(value) {
    const area = typeof value === 'number' || typeof value === 'string' ? Number(value) : NaN;
    if (!Number.isFinite(area) || area < 1 || area > 10000000)
        throw new RangeError('装修计费面积无效');
    return {
        low: area * (1267430.22 / 850),
        central: area * (3652364.1555 / 2217),
        high: area * (770054.04 / 399),
    };
}
function createV3Input() {
    return {
        calibrationVersion: 2, firstFloorWallTile: 'pending', firstFloorWallTileArea: '',
        spans: '', ceiling: 'shaped', water: 'full',
        stairwall: 'pending', rail: 'pending', plaster: 'pending', slab: 'pending',
        fill: 'pending', art: 'pending', window: 'pending', baldoor: 'pending',
        plasterArea: '', slabArea: '', fillArea: '', artArea: '', windowArea: '',
        sashes: '', baldoorArea: '', windowQuote: '',
    };
}
