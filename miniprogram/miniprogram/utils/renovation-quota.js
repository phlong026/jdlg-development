"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.DEFAULT_RENOVATION_QUOTA_ID = void 0;
exports.resolveRenovationQuota = resolveRenovationQuota;
// 已存报价按版本号复算。修改价格、计量规则或默认范围时新增版本，并保留历史配置。
exports.DEFAULT_RENOVATION_QUOTA_ID = 'quanzhou-selfbuilt-villa-2026-12-v1';
const qty = {
    area: (factor) => ({ source: 'area', factor }),
    room: (room) => ({ source: 'room', room }),
    metric: (room, field) => ({ source: 'metric', room, field }),
    whole: (field) => ({ source: 'whole', field }),
};
function item(id, name, unit, rule, materialUnitPrice, laborAuxUnitPrice) {
    return { id, name, unit, rule, materialUnitPrice, laborAuxUnitPrice };
}
const baseSpaces = [
    {
        id: 'bedroom', name: '卧室',
        groups: [
            { id: 'ceiling', name: '天花板', items: [
                    item('bedroom.ceiling.primer', '顶面墙固', '㎡', qty.metric('bedroom', 'ceilingArea'), 0, 9.6),
                    item('bedroom.ceiling.putty', '顶面腻子', '㎡', qty.metric('bedroom', 'ceilingArea'), 0, 28),
                    item('bedroom.ceiling.latex', '顶面乳胶漆', '㎡', qty.metric('bedroom', 'ceilingArea'), 0, 17.6),
                    item('bedroom.ceiling.gypsum_line', '顶面石膏线', 'm', qty.metric('bedroom', 'perimeter'), 0, 28),
                    item('bedroom.ceiling.curtain_box', '窗帘盒', 'm', qty.metric('bedroom', 'curtainBoxLength'), 0, 126),
                ] },
            { id: 'wall', name: '墙面', items: [
                    item('bedroom.wall.primer', '墙面墙固', '㎡', qty.metric('bedroom', 'wallArea'), 0, 9.6),
                    item('bedroom.wall.putty', '墙面腻子', '㎡', qty.metric('bedroom', 'wallArea'), 0, 28),
                    item('bedroom.wall.mesh', '墙面挂网', '㎡', qty.metric('bedroom', 'wallArea'), 0, 9.6),
                ] },
            { id: 'floor', name: '地面', items: [
                    item('bedroom.floor.seam', '地砖美缝', '㎡', qty.metric('bedroom', 'floorArea'), 0, 24),
                    item('bedroom.floor.tile', '地砖铺贴', '㎡', qty.metric('bedroom', 'floorArea'), 112, 80),
                    item('bedroom.floor.skirting', '踢脚线', 'm', qty.metric('bedroom', 'skirtingLength'), 8, 24),
                ] },
            { id: 'door', name: '室内门', items: [
                    item('bedroom.door.bedroom_door', '卧室门', '套', qty.room('bedroom'), 1200, 0),
                ] },
        ],
    },
    {
        id: 'living', name: '客餐厅',
        groups: [
            { id: 'ceiling', name: '天花板', items: [
                    item('living.ceiling.primer', '顶面墙固', '㎡', qty.metric('living', 'ceilingArea'), 0, 9.6),
                    item('living.ceiling.putty', '顶面腻子', '㎡', qty.metric('living', 'ceilingArea'), 0, 28),
                    item('living.ceiling.latex', '顶面乳胶漆', '㎡', qty.metric('living', 'ceilingArea'), 0, 17.6),
                    item('living.ceiling.gypsum_line', '顶面石膏线', 'm', qty.metric('living', 'perimeter'), 0, 20),
                    item('living.ceiling.curtain_box', '窗帘盒', 'm', qty.metric('living', 'curtainBoxLength'), 0, 126),
                ] },
            { id: 'wall', name: '墙面', items: [
                    item('living.wall.primer', '墙面墙固', '㎡', qty.metric('living', 'wallArea'), 0, 9.6),
                    item('living.wall.putty', '墙面腻子', '㎡', qty.metric('living', 'wallArea'), 0, 28),
                    item('living.wall.latex', '墙面乳胶漆', '㎡', qty.metric('living', 'wallArea'), 0, 17.6),
                    item('living.wall.tv_background', '电视背景墙', '㎡', qty.metric('living', 'tvBackgroundArea'), 400, 80),
                ] },
            { id: 'floor', name: '地面', items: [
                    item('living.floor.tile', '地砖铺贴', '㎡', qty.metric('living', 'floorArea'), 96, 80),
                    item('living.floor.seam', '地砖美缝', '㎡', qty.metric('living', 'floorArea'), 0, 24),
                    item('living.floor.skirting', '踢脚线', 'm', qty.metric('living', 'skirtingLength'), 8, 24),
                ] },
            { id: 'threshold', name: '门槛石', items: [
                    item('living.threshold.stone', '客餐厅门槛石', '块', qty.metric('living', 'count'), 56, 56),
                ] },
        ],
    },
    {
        id: 'kitchen', name: '厨房',
        groups: [
            { id: 'ceiling', name: '天花板', items: [item('kitchen.ceiling.aluminum', '铝扣板吊顶', '㎡', qty.metric('kitchen', 'ceilingArea'), 112, 16)] },
            { id: 'wall', name: '墙面', items: [
                    item('kitchen.wall.tile', '墙砖铺贴', '㎡', qty.metric('kitchen', 'wallArea'), 72, 80),
                    item('kitchen.wall.pipe_wrap', '厨房包管', '项', qty.metric('kitchen', 'pipeEquivalent'), 0, 400),
                ] },
            { id: 'floor', name: '地面', items: [
                    item('kitchen.floor.leak', '地面防漏处理', '㎡', qty.metric('kitchen', 'floorArea'), 0, 52),
                    item('kitchen.floor.tile', '地砖铺贴', '㎡', qty.metric('kitchen', 'floorArea'), 56, 80),
                    item('kitchen.floor.threshold', '厨房门槛石', '块', qty.metric('kitchen', 'count'), 40, 56),
                ] },
            { id: 'kitchenware', name: '厨具', items: [
                    item('kitchen.utensils.cabinet', '橱柜', 'm', qty.metric('kitchen', 'cabinetLength'), 1600, 0),
                    item('kitchen.utensils.sink', '水槽龙头', '套', qty.room('kitchen'), 400, 0),
                    item('kitchen.utensils.hardware', '五金安装', '项', qty.area(0.1), 80, 4),
                    item('kitchen.utensils.hood_stove', '烟机灶具', '套', qty.room('kitchen'), 2400, 0),
                ] },
            { id: 'door', name: '室内门', items: [
                    item('kitchen.door.threshold', '厨房门槛石', '块', qty.metric('kitchen', 'count'), 56, 56),
                    item('kitchen.door.sliding', '厨房推拉门', '套', qty.room('kitchen'), 1440, 0),
                ] },
            { id: 'lighting', name: '灯具', items: [item('kitchen.light.main', '厨房灯', '套', qty.room('kitchen'), 80, 40)] },
        ],
    },
    {
        id: 'bathroom', name: '卫生间',
        groups: [
            { id: 'ceiling', name: '天花板', items: [item('bathroom.ceiling.aluminum', '铝扣板吊顶', '㎡', qty.metric('bathroom', 'ceilingArea'), 112, 16)] },
            { id: 'wall', name: '墙面', items: [
                    item('bathroom.wall.waterproof', '墙面防水', '㎡', qty.metric('bathroom', 'wallArea'), 0, 52),
                    item('bathroom.wall.pipe', '上下水管', '项', qty.room('bathroom'), 56, 0),
                    item('bathroom.wall.vertical_pipe', '立管包管', '项', qty.metric('bathroom', 'pipeEquivalent'), 0, 280),
                    item('bathroom.wall.tile', '墙砖铺贴', '㎡', qty.metric('bathroom', 'wallArea'), 64, 80),
                ] },
            { id: 'floor', name: '地面', items: [
                    item('bathroom.floor.tile', '地砖铺贴', '㎡', qty.metric('bathroom', 'floorArea'), 56, 80),
                    item('bathroom.floor.sunken', '下沉式沉箱处理', '㎡', qty.metric('bathroom', 'floorArea'), 0, 224),
                    item('bathroom.floor.threshold', '卫生间门槛石', '块', qty.room('bathroom'), 40, 56),
                ] },
            { id: 'sanitary', name: '卫浴用具', items: [
                    item('bathroom.fixtures.toilet', '马桶', '套', qty.room('bathroom'), 800, 160),
                    item('bathroom.fixtures.basin', '洗手盆', '套', qty.room('bathroom'), 1280, 40),
                    item('bathroom.fixtures.shower', '花洒', '套', qty.room('bathroom'), 680, 0),
                    item('bathroom.fixtures.heater', '风暖浴霸', '个', qty.room('bathroom'), 800, 0),
                ] },
            { id: 'door', name: '室内门', items: [
                    item('bathroom.door.threshold', '卫生间门槛石', '块', qty.room('bathroom'), 56, 56),
                    item('bathroom.door.aluminum', '铝合金门', '套', qty.room('bathroom'), 880, 0),
                ] },
        ],
    },
    {
        id: 'balcony', name: '阳台',
        groups: [
            { id: 'ceiling', name: '天花板', items: [
                    item('balcony.ceiling.primer', '顶面墙固', '㎡', qty.metric('balcony', 'ceilingArea'), 0, 9.6),
                    item('balcony.ceiling.putty', '顶面腻子', '㎡', qty.metric('balcony', 'ceilingArea'), 0, 28),
                    item('balcony.ceiling.latex', '顶面乳胶漆', '㎡', qty.metric('balcony', 'ceilingArea'), 0, 17.6),
                ] },
            { id: 'wall', name: '墙面', items: [item('balcony.wall.vertical_pipe', '阳台立管', '项', qty.metric('balcony', 'pipeEquivalent'), 0, 280)] },
            { id: 'floor', name: '地面', items: [item('balcony.floor.tile', '地砖铺贴', '㎡', qty.metric('balcony', 'floorArea'), 56, 80)] },
        ],
    },
    {
        id: 'common', name: '全屋公共',
        groups: [
            { id: 'utilities', name: '水电改造', items: [
                    item('common.utilities.switch_wiring', '开关插座布线', '位', qty.area(0.6), 38.5, 35.75),
                    item('common.utilities.network_tv', '网络电视点位', '位', qty.whole('networkTvPoints'), 77, 71.5),
                    item('common.utilities.switch_install', '开关插座安装', '位', qty.area(0.6), 16.5, 5.5),
                    item('common.utilities.electric_box', '电箱', '个', qty.whole('electricBoxCount'), 165, 220),
                    item('common.utilities.water_pipe', '给水管', 'm', qty.area(0.4), 23.65, 24.75),
                    item('common.utilities.channel_repair', '开槽修复', '项', qty.whole('channelRepairCount'), 110, 440),
                ] },
            { id: 'handling', name: '搬运清洁', items: [
                    item('common.cleaning.handling', '材料搬运', '㎡', qty.area(1), 0, 8),
                    item('common.cleaning.daily', '日常保洁', '㎡', qty.area(1), 0, 6.4),
                    item('common.cleaning.garbage', '垃圾清运', '㎡', qty.area(1), 0, 9.6),
                ] },
            { id: 'demolition', name: '拆改与保护', items: [
                    item('common.protection.corner', '阴阳角处理', '㎡', qty.area(1), 0, 4.8),
                    item('common.protection.finished', '成品保护', '㎡', qty.area(1), 0, 4.48),
                ] },
        ],
    },
];
const quanzhou202612 = {
    id: 'quanzhou-selfbuilt-villa-2026-12-v1',
    name: '泉州自建别墅',
    region: { province: '福建', city: '泉州' },
    defaults: {
        fees: { management: true, design: true, tax: false },
        scope: {
            calibrationVersion: 2, entranceDoor: 'pending', firstFloorWallTile: 'pending',
            ceiling: 'shaped', water: 'full', stairwall: 'pending', rail: 'pending',
            plaster: 'pending', slab: 'pending', fill: 'pending', art: 'pending', window: 'pending', baldoor: 'pending',
        },
    },
    quick: {
        houseType: 'new', height: 3, style: '现代简约',
        standards: { low: 'economy', central: 'standard', high: 'quality' },
        // 四户首层计费面积约133～167㎡。分层、房数均为缺省户型，用户可逐层调整。
        floors: { areaPerFloor: 150, min: 1, max: 6 },
        roomsPerFloor: { bedroom: 2, living: 1, kitchen: 0, bathroom: 1, balcony: 0 },
        roomsOnce: { bedroom: 0, living: 0, kitchen: 1, bathroom: 0, balcony: 1 },
    },
    pricing: {
        materialStandardMultipliers: { economy: 0.7, standard: 1, quality: 1.2 },
        laborAuxStandardMultipliers: { economy: 1, standard: 1, quality: 1 },
        legacyStandardMultipliers: { economy: 0.7, standard: 1, quality: 1.2 },
        houseMultipliers: { new: 1, old: 1.1087 },
        auxiliaryReference: 12058, laborReference: 28952,
        // 当前公开报价协议校验同一组费率；新增不同费率的版本时同步扩展快照校验。
        fees: [
            { id: 'management', name: '管理费', rate: 0.1 },
            { id: 'design', name: '设计费', rate: 0.04 },
            { id: 'tax', name: '税金', rate: 0.034 },
        ],
    },
    geometry: {
        areaWeights: { bedroom: 12, living: 20, kitchen: 8, bathroom: 5, balcony: 6 },
        roomRatios: { bedroom: 1.25, living: 1.5, kitchen: 1.4, bathroom: 1.2, balcony: 2 },
        minPlanRatio: 0.4, maxPlanRatio: 2.5, defaultHeight: 3, pipeReferenceHeight: 3,
        doorWidth: 0.9, balconyDoorWidth: 1.6, doorHeight: 2.1, doorWallFraction: 0.2,
        windowWidthFraction: 0.4, minWindowWidth: 0.6, maxWindowWidth: 1.8, maxBalconyWindowWidth: 2.4,
        windowHeight: 1.5, windowWallFraction: 0.25, boxesPerFloor: 2,
    },
    baseSpaces,
    itemized: {
        // 厅、卧面层分别按样本顶面展开面积、吊顶面积和原计价合计折算。
        dryFinishes: {
            bedroom: { floor: 762.85, paint: 1112.1, puttyCost: 54090.8, suspended: 286.3, suspendedCost: 41261.5 },
            living: { floor: 883.7, paint: 1299, puttyCost: 62352, suspended: 627, suspendedCost: 90105 },
        },
        latex: 25, artUpgrade: 103 - 25, lightTroughLength: 158, lightTroughRate: 100,
        dryFloorTile: { material: 147130 / (1861 * 1.125), laborAux: 115 },
        firstFloorTile: { laborAux: 124, sampleWall: 749, sampleLivingFloor: 342, sampleFootprint: 600.01 },
        // 全包样本399及438㎡。另两份只列工费。箱数允许在结果页独立修订。
        water: {
            full: {
                circuitMaterial: (399 * 60 + 438 * 65) / 837, circuitLabor: (399 * 50 + 438 * 30) / 837,
                supplyMaterial: (399 * 45 + 438 * 50) / 837, supplyLabor: 25, boxMaterial: 200, boxLabor: (6 * 100 + 2 * 300) / 8,
            },
            labor: { circuitMaterial: 0, circuitLabor: 60, supplyMaterial: 0, supplyLabor: 30, boxMaterial: 0, boxLabor: 100 },
            channelRepair: 18,
        },
        stair: {
            steps: 316, spans: 14, treadWork: 51950 / 316, treadMaterial: 180, soffit: 645, soffitPutty: 26440 / 645,
            wall: 648, wallSpans: 11, tileMaterial: 65 / 0.72, tileWork: 115,
            rail: 64, railSpans: 6, railMaterial: 31250 / 64, railWork: 9550 / 64,
            baseLength: 20, baseMaterial: 350, baseWork: 180,
        },
        base: {
            plaster: { treated: 3741, reference: 1367, rate: 179518 / 3741 },
            slab: { treated: 368, reference: 375, rate: 27445 / 368 },
            fill: { treated: 115, reference: 109.5, rate: 35 },
        },
        openings: {
            entranceDoorCount: 1, entranceDoor: (16000 + 12000 + 15000 + 12000) / 4,
            windowArea: 150, windowReference: 850, sashes: 43, windowMaterial: 700, sashMaterial: 750,
            balconyDoorArea: 60, balconyDoorReference: 1380, balconyDoorMaterial: 850,
        },
    },
};
function freezeConfig(value) {
    if (value && typeof value === 'object' && !Object.isFrozen(value)) {
        Object.values(value).forEach(freezeConfig);
        Object.freeze(value);
    }
    return value;
}
// 旧记录没有定额标记；其使用的历史版本与将来的默认版本独立。
const historicQuota = freezeConfig(quanzhou202612);
const versions = new Map([[historicQuota.id, historicQuota]]);
function resolveRenovationQuota(quotaId) {
    if (quotaId === undefined)
        return historicQuota;
    const selected = typeof quotaId === 'string' ? versions.get(quotaId) : undefined;
    if (!selected)
        throw new RangeError('不支持的装修定额版本');
    return selected;
}
