import type { ReactNode } from "react";
import { createBrowserRouter } from "react-router-dom";
import AuthRoute from "@/components/AuthRoute";
import RequirePerm, { HomeRedirect } from "@/components/RequirePerm";
import Container from "@/container/container";
import { P } from "@/perms";
import Login from "@/pages/Login";
import Overview from "@/pages/Overview";
import Jobs from "@/pages/Jobs";
import Dependencies from "@/pages/Dependencies";
import Runs from "@/pages/Runs";
import RunDetail from "@/pages/RunDetail";
import Executors from "@/pages/Executors";
import Alerts from "@/pages/Alerts";
import AlertSettings from "@/pages/AlertSettings";
import Report from "@/pages/Report";
import Audit from "@/pages/Audit";
import Users from "@/pages/Users";
import ChangePassword from "@/pages/ChangePassword";
import NotFound from "@/pages/NotFound";

// 每个页面所需的功能权限。普通用户直接输入地址访问时显示「没有权限」，而不是报错。
const page = (perm: string, element: ReactNode) => <RequirePerm perm={perm}>{element}</RequirePerm>;

// 中心对页面内的每个路径均返回首页（index.html），因此使用普通的浏览器路由。
export default createBrowserRouter([
  { path: "/login", element: <Login /> },
  {
    path: "/",
    element: (
      <AuthRoute>
        <Container />
      </AuthRoute>
    ),
    children: [
      { index: true, element: <HomeRedirect /> },
      { path: "overview", element: page(P.overviewView, <Overview />) },
      { path: "jobs", element: page(P.jobsView, <Jobs />) },
      { path: "dependencies", element: page(P.dependenciesView, <Dependencies />) },
      { path: "runs", element: page(P.runsView, <Runs />) },
      { path: "runs/:runId", element: page(P.runsView, <RunDetail />) },
      { path: "executors", element: page(P.executorsView, <Executors />) },
      { path: "alerts", element: page(P.alertsView, <Alerts />) },
      { path: "alert-settings", element: page(P.alertSettingsView, <AlertSettings />) },
      { path: "report", element: page(P.reportView, <Report />) },
      { path: "audit", element: page(P.auditView, <Audit />) },
      { path: "users", element: <RequirePerm admin><Users /></RequirePerm> },
      { path: "password", element: <ChangePassword /> },
      { path: "*", element: <NotFound /> },
    ],
  },
]);
