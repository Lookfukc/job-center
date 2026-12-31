import { Button, Result } from "antd";
import { useNavigate } from "react-router-dom";

function NotFound() {
  const navigate = useNavigate();
  return (
    <div className="page">
      <div className="panel">
        <Result
          status="404"
          title="404"
          subTitle="页面不存在或已迁移"
          extra={
            <Button type="primary" onClick={() => navigate("/overview")}>
              返回概览
            </Button>
          }
        />
      </div>
    </div>
  );
}

export default NotFound;
