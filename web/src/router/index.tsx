import { createBrowserRouter, Navigate } from "react-router-dom";
import AuthRoute from "@/components/AuthRoute";
import Container from "@/container/container";
import Login from "@/pages/Login";
import Overview from "@/pages/Overview";
import Jobs from "@/pages/Jobs";
import Runs from "@/pages/Runs";
import RunDetail from "@/pages/RunDetail";
import Executors from "@/pages/Executors";
import Report from "@/pages/Report";
import ChangePassword from "@/pages/ChangePassword";
import NotFound from "@/pages/NotFound";

// 中心对页面里的每个路径都返回首页（index.html），所以用普通的浏览器路由。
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
      { index: true, element: <Navigate to="/overview" replace /> },
      { path: "overview", element: <Overview /> },
      { path: "jobs", element: <Jobs /> },
      { path: "runs", element: <Runs /> },
      { path: "runs/:runId", element: <RunDetail /> },
      { path: "executors", element: <Executors /> },
      { path: "report", element: <Report /> },
      { path: "password", element: <ChangePassword /> },
      { path: "*", element: <NotFound /> },
    ],
  },
]);
