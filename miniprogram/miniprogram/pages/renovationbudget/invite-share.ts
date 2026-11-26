const TITLE = '10秒估算装修报价\n装修从这里开始';

export function renovationInviteChatShare() {
  return {
    title: TITLE,
    path: '/pages/renovationbudget/index',
    imageUrl: '/pages/renovationbudget/assets/invite-chat.jpg',
  };
}

export function renovationInviteTimelineShare() {
  return {
    title: TITLE,
    query: '',
    imageUrl: '/pages/renovationbudget/assets/invite-timeline.jpg',
  };
}
