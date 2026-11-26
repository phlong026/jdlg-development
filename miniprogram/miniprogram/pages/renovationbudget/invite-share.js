"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.renovationInviteChatShare = renovationInviteChatShare;
exports.renovationInviteTimelineShare = renovationInviteTimelineShare;
const TITLE = '10秒估算装修报价\n装修从这里开始';
function renovationInviteChatShare() {
    return {
        title: TITLE,
        path: '/pages/renovationbudget/index',
        imageUrl: '/pages/renovationbudget/assets/invite-chat.jpg',
    };
}
function renovationInviteTimelineShare() {
    return {
        title: TITLE,
        query: '',
        imageUrl: '/pages/renovationbudget/assets/invite-timeline.jpg',
    };
}
