import { Events } from '@wailsio/runtime';
import './style.css';
import './app.css';
import './ttyphoon.js';
import { initRemoteSSH } from './remote-ssh.js';

initRemoteSSH();
void Events.Emit('ttyphoon:frontend-ready');
