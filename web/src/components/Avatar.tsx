import React, {useEffect, useState} from 'react';
import {Image, Platform, Text, View} from 'react-native';
import {useQuery} from '@tanstack/react-query';
import {avatarColorsFor, radii, typography} from '../theme/tokens';
import {getAvatarVersions} from '../shared/api/endpoints';
import {useAuth} from '../features/auth/AuthProvider';
export function Avatar({
  name,
  username,
  imageUrl,
  size = 32,
}: {
  name: string;
  username?: string;
  imageUrl?: string;
  size?: number;
}) {
  const {demo} = useAuth();
  const [c0] = avatarColorsFor(username || name || '?');
  const [imgOk, setImgOk] = useState(true);
  const u = (username || '').trim();
  const directUrl = (imageUrl || '').trim();
  const versionsQ = useQuery({
    queryKey: ['avatar-versions'],
    queryFn: getAvatarVersions,
    enabled: !demo && !directUrl,
    staleTime: 30000,
    retry: 1,
  });
  const ver = !directUrl && u ? (versionsQ.data?.users || {})[u] : undefined;
  const src =
    directUrl || (u && ver != null ? `/api/me/avatar?user=${encodeURIComponent(u)}&v=${ver}` : '');
  useEffect(() => {
    setImgOk(true);
  }, [src]);
  const showImg = !!src && imgOk;
  const noScrollbarGutter = Platform.OS === 'web' ? ({scrollbarGutter: 'auto'} as any) : null;
  return (
    <View
      style={{
        width: size,
        height: size,
        minWidth: size,
        minHeight: size,
        borderRadius: radii.avatar,
        backgroundColor: c0,
        alignItems: 'center',
        justifyContent: 'center',
        overflow: 'hidden',
        flexShrink: 0,
        ...noScrollbarGutter,
      }}
    >
      {showImg && Platform.OS === 'web' ? (
        React.createElement('img', {
          src,
          alt: '',
          draggable: false,
          onError: () => setImgOk(false),
          style: {
            width: size,
            height: size,
            minWidth: size,
            minHeight: size,
            maxWidth: 'none',
            maxHeight: 'none',
            display: 'block',
            objectFit: 'cover',
            borderRadius: radii.avatar,
            scrollbarGutter: 'auto',
          },
        })
      ) : showImg ? (
        <Image
          source={{uri: src}}
          resizeMode="cover"
          style={{width: size, height: size, borderRadius: radii.avatar}}
          onError={() => setImgOk(false)}
        />
      ) : (
        <Text
          style={{
            color: '#fff',
            fontSize: size * 0.42,
            fontWeight: typography.weight.bold,
          }}
        >
          {(name || u || '?').slice(0, 1)}
        </Text>
      )}
    </View>
  );
}
