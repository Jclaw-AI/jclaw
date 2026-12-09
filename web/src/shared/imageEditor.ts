export type ImageEditorLabels = {
  title: string;
  hint: string;
  draw: string;
  crop: string;
  rotate: string;
  undo: string;
  clear: string;
  reset: string;
  original: string;
  cancel: string;
  confirm: string;
};
export type AnnotationPoint = {
  x: number;
  y: number;
};
export type AnnotationStroke = {
  color: string;
  width: number;
  points: AnnotationPoint[];
};
type EditorMode = 'draw' | 'crop';
const PEN_COLORS = ['#ff3b30', '#ffcc00', '#34c759', '#0a84ff', '#ffffff'];
export function rotateAnnotationStrokes(
  strokes: AnnotationStroke[],
  oldHeight: number,
): AnnotationStroke[] {
  return strokes.map((stroke) => ({
    ...stroke,
    points: stroke.points.map((point) => ({x: oldHeight - point.y, y: point.x})),
  }));
}
export function cropRectInSource(
  start: AnnotationPoint,
  end: AnnotationPoint,
  previewWidth: number,
  previewHeight: number,
  sourceWidth: number,
  sourceHeight: number,
) {
  const x = Math.round((Math.min(start.x, end.x) * sourceWidth) / previewWidth);
  const y = Math.round((Math.min(start.y, end.y) * sourceHeight) / previewHeight);
  const width = Math.min(
    sourceWidth - x,
    Math.round((Math.abs(end.x - start.x) * sourceWidth) / previewWidth),
  );
  const height = Math.min(
    sourceHeight - y,
    Math.round((Math.abs(end.y - start.y) * sourceHeight) / previewHeight),
  );
  return {x, y, width, height};
}
function makeButton(label: string, primary = false) {
  const el = document.createElement('button');
  el.type = 'button';
  el.textContent = label;
  Object.assign(el.style, {
    border: `1px solid ${primary ? '#1677ff' : '#667085'}`,
    background: primary ? '#1677ff' : '#fff',
    color: primary ? '#fff' : '#344054',
    borderRadius: '8px',
    padding: '9px 14px',
    cursor: 'pointer',
    fontWeight: '600',
  });
  return el;
}
function setActive(button: HTMLButtonElement, active: boolean) {
  button.style.background = active ? '#1677ff' : '#fff';
  button.style.borderColor = active ? '#1677ff' : '#667085';
  button.style.color = active ? '#fff' : '#344054';
}
function encodeCanvas(canvas: HTMLCanvasElement, mime: string): Promise<Blob> {
  return new Promise((resolve, reject) =>
    canvas.toBlob(
      (blob) => (blob ? resolve(blob) : reject(new Error('image encode failed'))),
      ['image/png', 'image/webp'].includes(mime) ? mime : 'image/jpeg',
      0.9,
    ),
  );
}
function drawStroke(ctx: CanvasRenderingContext2D, stroke: AnnotationStroke) {
  if (!stroke.points.length) return;
  ctx.beginPath();
  ctx.strokeStyle = stroke.color;
  ctx.fillStyle = stroke.color;
  ctx.lineWidth = stroke.width;
  ctx.lineCap = 'round';
  ctx.lineJoin = 'round';
  ctx.moveTo(stroke.points[0].x, stroke.points[0].y);
  for (const point of stroke.points.slice(1)) ctx.lineTo(point.x, point.y);
  if (stroke.points.length === 1) {
    ctx.arc(stroke.points[0].x, stroke.points[0].y, stroke.width / 2, 0, Math.PI * 2);
    ctx.fill();
  } else {
    ctx.stroke();
  }
}
export async function editImageFile(file: File, labels: ImageEditorLabels): Promise<File | null> {
  if (typeof document === 'undefined' || !file.type.startsWith('image/')) return file;
  const objectUrl = URL.createObjectURL(file);
  try {
    const image = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image();
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error('image decode failed'));
      el.src = objectUrl;
    });
    const source = document.createElement('canvas');
    source.width = image.naturalWidth;
    source.height = image.naturalHeight;
    source.getContext('2d')!.drawImage(image, 0, 0);
    return await new Promise<File | null>((resolve) => {
      const overlay = document.createElement('div');
      Object.assign(overlay.style, {
        position: 'fixed',
        inset: '0',
        zIndex: '100000',
        background: 'rgba(12,18,28,.96)',
        display: 'flex',
        flexDirection: 'column',
        padding: '18px',
        boxSizing: 'border-box',
      });
      overlay.setAttribute('role', 'dialog');
      overlay.setAttribute('aria-modal', 'true');
      const heading = document.createElement('div');
      heading.textContent = labels.title;
      Object.assign(heading.style, {
        color: '#fff',
        fontSize: '18px',
        fontWeight: '700',
        textAlign: 'center',
        marginBottom: '4px',
      });
      const hint = document.createElement('div');
      hint.textContent = labels.hint;
      Object.assign(hint.style, {
        color: '#cbd5e1',
        fontSize: '13px',
        textAlign: 'center',
        marginBottom: '10px',
      });
      const stage = document.createElement('div');
      Object.assign(stage.style, {
        flex: '1',
        minHeight: '0',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
      });
      const preview = document.createElement('canvas');
      preview.setAttribute('aria-label', labels.title);
      Object.assign(preview.style, {
        maxWidth: '100%',
        maxHeight: '100%',
        touchAction: 'none',
        cursor: 'crosshair',
        boxShadow: '0 8px 30px rgba(0,0,0,.4)',
        background: '#111827',
      });
      stage.appendChild(preview);
      const tools = document.createElement('div');
      Object.assign(tools.style, {
        display: 'flex',
        gap: '8px',
        justifyContent: 'center',
        alignItems: 'center',
        flexWrap: 'wrap',
        marginTop: '12px',
      });
      const drawMode = makeButton(labels.draw);
      const cropMode = makeButton(labels.crop);
      const rotate = makeButton(labels.rotate);
      const undo = makeButton(labels.undo);
      const clear = makeButton(labels.clear);
      const reset = makeButton(labels.reset);
      const palette = document.createElement('div');
      Object.assign(palette.style, {
        display: 'flex',
        alignItems: 'center',
        gap: '7px',
        padding: '2px 5px',
      });
      let mode: EditorMode = 'draw';
      let penColor = PEN_COLORS[0];
      const colorButtons = PEN_COLORS.map((color) => {
        const button = document.createElement('button');
        button.type = 'button';
        button.title = color;
        button.setAttribute('aria-label', `${labels.draw} ${color}`);
        Object.assign(button.style, {
          width: '25px',
          height: '25px',
          padding: '0',
          borderRadius: '50%',
          cursor: 'pointer',
          background: color,
          border: color === penColor ? '3px solid #fff' : '2px solid #667085',
          boxShadow: color === '#ffffff' ? 'inset 0 0 0 1px #98a2b3' : 'none',
        });
        button.onclick = () => {
          penColor = color;
          mode = 'draw';
          updateMode();
          colorButtons.forEach((item) => {
            item.style.border = item === button ? '3px solid #fff' : '2px solid #667085';
          });
        };
        palette.appendChild(button);
        return button;
      });
      tools.append(drawMode, cropMode, palette, undo, clear, rotate, reset);
      const actions = document.createElement('div');
      Object.assign(actions.style, {
        display: 'flex',
        gap: '8px',
        justifyContent: 'center',
        flexWrap: 'wrap',
        marginTop: '10px',
      });
      const cancel = makeButton(labels.cancel);
      const original = makeButton(labels.original);
      const confirm = makeButton(labels.confirm, true);
      actions.append(cancel, original, confirm);
      overlay.append(heading, hint, stage, tools, actions);
      document.body.appendChild(overlay);
      let cropStart: AnnotationPoint | null = null;
      let cropEnd: AnnotationPoint | null = null;
      let strokes: AnnotationStroke[] = [];
      let activeStroke: AnnotationStroke | null = null;
      const renderComposite = () => {
        const output = document.createElement('canvas');
        output.width = source.width;
        output.height = source.height;
        const ctx = output.getContext('2d')!;
        ctx.drawImage(source, 0, 0);
        for (const stroke of strokes) drawStroke(ctx, stroke);
        if (activeStroke) drawStroke(ctx, activeStroke);
        return output;
      };
      const draw = () => {
        const ctx = preview.getContext('2d')!;
        ctx.clearRect(0, 0, preview.width, preview.height);
        ctx.drawImage(source, 0, 0, preview.width, preview.height);
        ctx.save();
        ctx.scale(preview.width / source.width, preview.height / source.height);
        for (const stroke of strokes) drawStroke(ctx, stroke);
        if (activeStroke) drawStroke(ctx, activeStroke);
        ctx.restore();
        if (mode !== 'crop' || !cropStart || !cropEnd) return;
        const x = Math.min(cropStart.x, cropEnd.x);
        const y = Math.min(cropStart.y, cropEnd.y);
        const width = Math.abs(cropEnd.x - cropStart.x);
        const height = Math.abs(cropEnd.y - cropStart.y);
        ctx.fillStyle = 'rgba(0,0,0,.46)';
        ctx.fillRect(0, 0, preview.width, y);
        ctx.fillRect(0, y, x, height);
        ctx.fillRect(x + width, y, preview.width - x - width, height);
        ctx.fillRect(0, y + height, preview.width, preview.height - y - height);
        ctx.strokeStyle = '#fff';
        ctx.lineWidth = 2;
        ctx.strokeRect(x, y, width, height);
      };
      const fit = () => {
        const scale = Math.min(
          Math.max(1, stage.clientWidth) / source.width,
          Math.max(1, stage.clientHeight) / source.height,
          1,
        );
        preview.width = Math.max(1, Math.round(source.width * scale));
        preview.height = Math.max(1, Math.round(source.height * scale));
        draw();
      };
      const previewPoint = (event: PointerEvent): AnnotationPoint => {
        const rect = preview.getBoundingClientRect();
        return {
          x: Math.max(
            0,
            Math.min(preview.width, ((event.clientX - rect.left) * preview.width) / rect.width),
          ),
          y: Math.max(
            0,
            Math.min(preview.height, ((event.clientY - rect.top) * preview.height) / rect.height),
          ),
        };
      };
      const sourcePoint = (point: AnnotationPoint): AnnotationPoint => ({
        x: (point.x * source.width) / preview.width,
        y: (point.y * source.height) / preview.height,
      });
      const updateMode = () => {
        setActive(drawMode, mode === 'draw');
        setActive(cropMode, mode === 'crop');
        preview.style.cursor = mode === 'draw' ? 'crosshair' : 'cell';
        draw();
      };
      preview.onpointerdown = (event) => {
        preview.setPointerCapture(event.pointerId);
        const point = previewPoint(event);
        if (mode === 'draw') {
          const sourceScale = Math.max(
            source.width / preview.width,
            source.height / preview.height,
          );
          activeStroke = {
            color: penColor,
            width: Math.max(3, 4 * sourceScale),
            points: [sourcePoint(point)],
          };
        } else {
          cropStart = point;
          cropEnd = point;
        }
        draw();
      };
      preview.onpointermove = (event) => {
        if (!preview.hasPointerCapture(event.pointerId)) return;
        const point = previewPoint(event);
        if (mode === 'draw' && activeStroke) activeStroke.points.push(sourcePoint(point));
        if (mode === 'crop' && cropStart) cropEnd = point;
        draw();
      };
      const finishPointer = (event: PointerEvent) => {
        if (!preview.hasPointerCapture(event.pointerId)) return;
        if (mode === 'draw' && activeStroke) {
          activeStroke.points.push(sourcePoint(previewPoint(event)));
          strokes.push(activeStroke);
          activeStroke = null;
        } else if (mode === 'crop' && cropStart) {
          cropEnd = previewPoint(event);
        }
        preview.releasePointerCapture(event.pointerId);
        draw();
      };
      preview.onpointerup = finishPointer;
      preview.onpointercancel = finishPointer;
      const finish = (result: File | null) => {
        window.removeEventListener('resize', fit);
        window.removeEventListener('keydown', onKey);
        overlay.remove();
        resolve(result);
      };
      const onKey = (event: KeyboardEvent) => {
        if (event.key === 'Escape') finish(null);
        if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'z') {
          event.preventDefault();
          strokes.pop();
          draw();
        }
      };
      drawMode.onclick = () => {
        mode = 'draw';
        updateMode();
      };
      cropMode.onclick = () => {
        mode = 'crop';
        updateMode();
      };
      undo.onclick = () => {
        strokes.pop();
        draw();
      };
      clear.onclick = () => {
        strokes = [];
        activeStroke = null;
        draw();
      };
      reset.onclick = () => {
        cropStart = null;
        cropEnd = null;
        draw();
      };
      rotate.onclick = () => {
        const oldWidth = source.width;
        const oldHeight = source.height;
        const rotated = document.createElement('canvas');
        rotated.width = oldHeight;
        rotated.height = oldWidth;
        const ctx = rotated.getContext('2d')!;
        ctx.translate(rotated.width, 0);
        ctx.rotate(Math.PI / 2);
        ctx.drawImage(source, 0, 0);
        source.width = rotated.width;
        source.height = rotated.height;
        source.getContext('2d')!.drawImage(rotated, 0, 0);
        strokes = rotateAnnotationStrokes(strokes, oldHeight);
        cropStart = null;
        cropEnd = null;
        fit();
      };
      cancel.onclick = () => finish(null);
      original.onclick = () => finish(file);
      confirm.onclick = async () => {
        confirm.disabled = true;
        try {
          let output = renderComposite();
          if (
            cropStart &&
            cropEnd &&
            Math.abs(cropEnd.x - cropStart.x) >= 5 &&
            Math.abs(cropEnd.y - cropStart.y) >= 5
          ) {
            const crop = cropRectInSource(
              cropStart,
              cropEnd,
              preview.width,
              preview.height,
              source.width,
              source.height,
            );
            const cropped = document.createElement('canvas');
            cropped.width = crop.width;
            cropped.height = crop.height;
            cropped
              .getContext('2d')!
              .drawImage(
                output,
                crop.x,
                crop.y,
                crop.width,
                crop.height,
                0,
                0,
                crop.width,
                crop.height,
              );
            output = cropped;
          }
          const blob = await encodeCanvas(output, file.type);
          finish(new File([blob], file.name, {type: blob.type, lastModified: Date.now()}));
        } catch {
          confirm.disabled = false;
        }
      };
      window.addEventListener('resize', fit);
      window.addEventListener('keydown', onKey);
      updateMode();
      requestAnimationFrame(fit);
    });
  } finally {
    URL.revokeObjectURL(objectUrl);
  }
}
