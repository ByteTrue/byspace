import type { ComponentType } from "react";
import { getFileIconSvg } from "@/widgets/file-icon-svg";
import { SvgXml } from "@/platform/svg-xml";

interface MaterialFileIconProps {
  size: number;
  color: string;
  strokeWidth?: number;
}

export function MaterialFileIcon({ fileName, size = 16 }: { fileName: string; size?: number }) {
  return <SvgXml xml={getFileIconSvg(fileName)} width={size} height={size} />;
}

export function createMaterialFileIcon(fileName: string): ComponentType<MaterialFileIconProps> {
  function BoundMaterialFileIcon({ size }: MaterialFileIconProps) {
    return <MaterialFileIcon fileName={fileName} size={size} />;
  }
  return BoundMaterialFileIcon;
}
