"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.quickRenovationLayout = quickRenovationLayout;
exports.quotaReferenceCaption = quotaReferenceCaption;
exports.estimateRange = estimateRange;
exports.createV3Input = createV3Input;
const renovation_quota_1 = require("./renovation-quota");
const { estimateRenovation } = require('./renovation-pricing');
function quickRenovationLayout(area, quotaId = renovation_quota_1.DEFAULT_RENOVATION_QUOTA_ID) {
    const { quick } = (0, renovation_quota_1.resolveRenovationQuota)(quotaId);
    if (!Number.isFinite(area) || area < 1 || area > 100000)
        throw new RangeError('装修计费面积无效');
    const floorCount = Math.max(quick.floors.min, Math.min(quick.floors.max, Math.ceil(area / quick.floors.areaPerFloor)));
    const floorArea = Math.round(area / floorCount * 100) / 100;
    const floors = Array.from({ length: floorCount }, (_, index) => {
        const rooms = { ...quick.roomsPerFloor };
        if (index === 0)
            rooms.kitchen += quick.roomsOnce.kitchen;
        if (index === floorCount - 1)
            rooms.balcony += quick.roomsOnce.balcony;
        return { index, name: `${index + 1}层`, height: null,
            area: index === floorCount - 1 ? Math.round((area - floorArea * index) * 100) / 100 : floorArea, rooms };
    });
    return { floorCount, floors, height: quick.height };
}
function quotaReferenceCaption(province, city, quotaId) {
    const { name, region } = (0, renovation_quota_1.resolveRenovationQuota)(quotaId);
    return province === region.province && city === region.city ? name : '参照' + name;
}
function estimateRange({ area, province, city, houseType, quotaId = renovation_quota_1.DEFAULT_RENOVATION_QUOTA_ID }) {
    const quota = (0, renovation_quota_1.resolveRenovationQuota)(quotaId);
    const layout = quickRenovationLayout(area, quotaId);
    const input = {
        ...layout, area, province, city, quotaId,
        width: null, depth: null, style: quota.quick.style,
        houseType: houseType ?? quota.quick.houseType, villaScope: quota.defaults.scope,
    };
    const estimate = (standard) => estimateRenovation({ ...input, standard }, { fees: quota.defaults.fees });
    return {
        low: estimate(quota.quick.standards.low).totalAmount,
        central: estimate(quota.quick.standards.central).totalAmount,
        high: estimate(quota.quick.standards.high).totalAmount,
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
