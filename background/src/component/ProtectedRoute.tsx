import {logout} from '../api/auth';
import React from 'react';
import {Navigate,useLocation} from 'react-router-dom';
import {useManagementSession} from './ManagementSession';
import './customerMigration.scss';

// crm_only 账号的路径白名单：客户管理、分享访问记录，以及（各看各的）销售总览。其余页面一律回到客户管理。
export const crmOnlyPaths=['/customer-management','/share-tracking','/sales-overview'];

const migrationSteps=<>
 <ol aria-label="小程序入口"><li>我的</li><li>工作台</li><li>客户管理</li></ol>
 <p className="migration-help">未看到入口？请确认使用本人微信，并联系机构核对授权。</p>
</>;

export default function ProtectedRoute({children}:{children:React.ReactNode}) {
 const session=useManagementSession();const location=useLocation();
 if(session.loading)return <div className="route-loading">正在核对账号权限…</div>;
 if(session.error)return <div className="route-loading"><div><p>{session.error}</p><button onClick={session.refresh}>重新检查</button> <a href="/admin/login">返回登录</a></div></div>;
 if(!session.user && location.pathname==='/customer-management'){
  return <main className="route-loading customer-migration">
   <section>
    <h1>请更新小程序</h1>
    <p>更新后，按以下步骤进入客户管理。</p>
    {migrationSteps}
    <a href="/admin/login">管理人员登录</a>
   </section>
  </main>;
 }
 if(!session.user)return <Navigate to="/login" replace/>;
 if(session.user.scope==='crm_only'&&session.user.crmNative)return <main className="route-loading customer-migration">
  <section>
   <h1>客户管理已迁入小程序</h1>
   <p>请使用本人微信进入小程序。</p>
   {migrationSteps}
   <button onClick={()=>void logout()}>退出管理账号</button>
  </section>
 </main>;
 if(session.user.crmNative&&location.pathname==='/sales-overview')return <Navigate to="/customer-management" replace/>;
 if(session.user.scope==='crm_only'&&!crmOnlyPaths.includes(location.pathname))return <Navigate to="/customer-management" replace/>;
 return <React.Fragment key={session.user.id}>{children}</React.Fragment>;
}
