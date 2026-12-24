import type { ReactNode } from "react";
import { Navigate } from "react-router-dom";
import { useAuthStore } from "@/stores";

interface Props {
  children: ReactNode;
}

const AuthRoute: React.FC<Props> = ({ children }) => {
  const token = useAuthStore((s) => s.access_token);
  return token ? <>{children}</> : <Navigate to="/login" replace />;
};

export default AuthRoute;
