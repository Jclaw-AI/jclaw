import React from 'react';
export type WebViewMessageEvent = {
  nativeEvent: {
    data: string;
  };
};
export const WebView = React.forwardRef<any, any>(function WebView(props, _ref) {
  const html = typeof props?.source?.html === 'string' ? props.source.html : '';
  const uri = props?.source?.uri;
  return (
    <iframe
      title="jclaw-call-bridge"
      srcDoc={uri ? undefined : html}
      src={uri}
      style={{border: 'none', width: '100%', height: '100%', ...(props.style || {})}}
    />
  );
});
export default {WebView};
