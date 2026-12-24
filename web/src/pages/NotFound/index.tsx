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
          subTitle="这个页面不存在，或者已经挪走了"
          extra={
            <Button type="primary" onClick={() => navigate("/overview")}>
              回到概览
            </Button>
          }
        />
      </div>
    </div>
  );
}

export default NotFound;
