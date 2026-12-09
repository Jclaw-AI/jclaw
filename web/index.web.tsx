import {AppRegistry} from 'react-native';
import App from './App';
AppRegistry.registerComponent('JclawDesktop', () => App);
const rootTag = document.getElementById('root');
AppRegistry.runApplication('JclawDesktop', {rootTag});
