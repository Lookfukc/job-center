import React from "react";
import type { ModalProps } from "antd";
import { Modal, Button } from "antd";

export interface CustomModalProps extends ModalProps {
  children?: React.ReactNode;
  footerCenter?: boolean; // 是否将 footer 按钮居中显示
}

const ModalBar: React.FC<CustomModalProps> = ({
  title = "提示", // 弹窗标题
  open, // 弹窗是否可见
  onOk, // 点击确定按钮的回调函数
  onCancel, // 点击取消按钮的回调函数
  children, // 弹窗内容
  footer, // 自定义底部内容
  footerCenter = false, // 是否将 footer 按钮居中显示
  maskClosable = true, // 点击蒙层是否允许关闭
  centered = false, // 是否垂直居中
  destroyOnHidden = false, // 弹窗关闭时是否销毁节点
  wrapClassName, // 弹窗外层容器的类名
  width, // 弹窗宽度
  classNames, // 自定义类名
  cancelText = "取消", // 取消按钮文本
  okText = "确认", // 确认按钮文本
  okType = "primary", // 确认按钮类型
  cancelButtonProps, // 取消按钮属性
  okButtonProps, // 确认按钮属性
  ...restProps // 剩余属性
}) => {
  return (
    <Modal
      title={title}
      open={open}
      onOk={onOk}
      onCancel={onCancel}
      maskClosable={maskClosable}
      centered={centered}
      destroyOnHidden={destroyOnHidden}
      wrapClassName={wrapClassName}
      width={width}
      classNames={classNames}
      footer={
        footer !== undefined ? (
          footer
        ) : (
          <div style={{ textAlign: footerCenter ? "center" : "right" }}>
            <Button onClick={onCancel as any} style={{ marginRight: 8 }} {...cancelButtonProps}>
              {cancelText}
            </Button>
            <Button type={okType as any} onClick={onOk} {...okButtonProps}>
              {okText}
            </Button>
          </div>
        )
      }
      {...restProps}
    >
      {children}
    </Modal>
  );
};

export default ModalBar;
