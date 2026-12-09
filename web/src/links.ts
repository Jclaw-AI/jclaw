// Outbound links. The APIRouter links carry this repository's referral code
// and UTM tags so sign-ups from JClaw can be counted.
const apirouter = 'https://apirouter.jp/register?aff=jclawai-jclaw&utm_campaign=jclaw&utm_source=jclaw-app'

export const apirouterSignup = (where: 'setup' | 'admin') => `${apirouter}&utm_medium=${where}`
