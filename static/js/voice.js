// ===== 实时语音通话模块（WebRTC P2P） =====

(function () {
    const iceServers = [
        { urls: 'stun:stun.l.google.com:19302' },
        { urls: 'stun:stun1.l.google.com:19302' },
    ];

    let myPlayerId = null;
    let localStream = null;
    let peers = {}; // peerId -> { pc, audioEl }
    let isMuted = false;
    let isInVoice = false;

    // DOM
    const voiceBtn = document.getElementById('voiceBtn');
    const voicePanel = document.getElementById('voicePanel');
    const voiceLeaveBtn = document.getElementById('voiceLeaveBtn');
    const voicePeersDiv = document.getElementById('voicePeers');
    const muteMicBtn = document.getElementById('muteMicBtn');

    // ===== 公共接口 =====
    window.voiceModule = {
        setPlayerId(id) {
            myPlayerId = id;
        },
        handleSignal(msg) {
            switch (msg.type) {
                case 'voice_peer_joined':
                    onPeerJoined(msg.peerId, msg.peerName);
                    break;
                case 'voice_peer_left':
                    onPeerLeft(msg.peerId);
                    break;
                case 'voice_offer':
                    onReceiveOffer(msg);
                    break;
                case 'voice_answer':
                    onReceiveAnswer(msg);
                    break;
                case 'voice_ice_candidate':
                    onReceiveIceCandidate(msg);
                    break;
            }
        }
    };

    // ===== 加入/离开语音 =====
    voiceBtn.addEventListener('click', async () => {
        if (isInVoice) {
            leaveVoice();
        } else {
            await joinVoice();
        }
    });

    voiceLeaveBtn.addEventListener('click', () => {
        leaveVoice();
    });

    // 静音/取消静音
    muteMicBtn.addEventListener('click', () => {
        isMuted = !isMuted;
        if (localStream) {
            localStream.getAudioTracks().forEach(track => {
                track.enabled = !isMuted;
            });
        }
        muteMicBtn.textContent = isMuted ? '🔇' : '🎤';
        muteMicBtn.classList.toggle('muted', isMuted);
    });

    async function joinVoice() {
        try {
            localStream = await navigator.mediaDevices.getUserMedia({
                audio: {
                    echoCancellation: true,
                    noiseSuppression: true,
                    autoGainControl: true,
                },
                video: false,
            });

            isInVoice = true;
            voiceBtn.classList.add('active');
            voicePanel.style.display = 'block';

            // 通知服务器加入语音
            if (window.gameWS) {
                window.gameWS.send({ type: 'voice_join' });
            }

            updateVoicePeersUI();
            console.log('已加入语音通话');
        } catch (err) {
            console.error('获取麦克风失败:', err);
            alert('无法访问麦克风，请检查浏览器权限设置');
        }
    }

    function leaveVoice() {
        // 关闭所有对等连接
        Object.keys(peers).forEach(peerId => {
            closePeer(peerId);
        });

        // 停止本地流
        if (localStream) {
            localStream.getTracks().forEach(track => track.stop());
            localStream = null;
        }

        isInVoice = false;
        isMuted = false;
        voiceBtn.classList.remove('active');
        voicePanel.style.display = 'none';
        muteMicBtn.textContent = '🎤';
        muteMicBtn.classList.remove('muted');

        // 通知服务器
        if (window.gameWS) {
            window.gameWS.send({ type: 'voice_leave' });
        }
    }

    // ===== 对等连接管理 =====
    function createPeerConnection(peerId) {
        const pc = new RTCPeerConnection({ iceServers });

        // 添加本地音频流
        if (localStream) {
            localStream.getTracks().forEach(track => {
                pc.addTrack(track, localStream);
            });
        }

        // ICE候选
        pc.onicecandidate = (event) => {
            if (event.candidate) {
                sendSignal({
                    type: 'voice_ice_candidate',
                    targetId: peerId,
                    candidate: event.candidate,
                });
            }
        };

        // 接收远程流
        pc.ontrack = (event) => {
            let audioEl = peers[peerId]?.audioEl;
            if (!audioEl) {
                audioEl = document.createElement('audio');
                audioEl.autoplay = true;
                audioEl.playsInline = true;
                document.body.appendChild(audioEl);
            }
            audioEl.srcObject = event.streams[0];
            if (peers[peerId]) {
                peers[peerId].audioEl = audioEl;
            }

            // 音频分析（用于显示说话状态）
            setupAudioAnalysis(peerId, event.streams[0]);
        };

        pc.onconnectionstatechange = () => {
            console.log(`Peer ${peerId} 连接状态:`, pc.connectionState);
            if (pc.connectionState === 'failed' || pc.connectionState === 'disconnected') {
                closePeer(peerId);
                updateVoicePeersUI();
            }
        };

        return pc;
    }

    // 新对等加入 -> 我方发起 offer
    async function onPeerJoined(peerId, peerName) {
        if (!isInVoice) return;

        console.log(`对等方加入语音: ${peerName} (${peerId})`);
        const pc = createPeerConnection(peerId);
        peers[peerId] = { pc, name: peerName, audioEl: null, speaking: false };

        try {
            const offer = await pc.createOffer();
            await pc.setLocalDescription(offer);

            sendSignal({
                type: 'voice_offer',
                targetId: peerId,
                sdp: offer,
            });
        } catch (err) {
            console.error('创建 offer 失败:', err);
        }

        updateVoicePeersUI();
    }

    // 收到 offer -> 回复 answer
    async function onReceiveOffer(msg) {
        if (!isInVoice) return;

        const peerId = msg.fromId;
        const peerName = msg.fromName;

        let peer = peers[peerId];
        if (!peer) {
            const pc = createPeerConnection(peerId);
            peer = { pc, name: peerName, audioEl: null, speaking: false };
            peers[peerId] = peer;
        }

        try {
            await peer.pc.setRemoteDescription(new RTCSessionDescription(msg.sdp));
            const answer = await peer.pc.createAnswer();
            await peer.pc.setLocalDescription(answer);

            sendSignal({
                type: 'voice_answer',
                targetId: peerId,
                sdp: answer,
            });
        } catch (err) {
            console.error('处理 offer 失败:', err);
        }

        updateVoicePeersUI();
    }

    // 收到 answer
    async function onReceiveAnswer(msg) {
        const peerId = msg.fromId;
        const peer = peers[peerId];
        if (!peer) return;

        try {
            await peer.pc.setRemoteDescription(new RTCSessionDescription(msg.sdp));
        } catch (err) {
            console.error('设置 answer 失败:', err);
        }
    }

    // 收到 ICE 候选
    async function onReceiveIceCandidate(msg) {
        const peerId = msg.fromId;
        const peer = peers[peerId];
        if (!peer) return;

        try {
            await peer.pc.addIceCandidate(new RTCIceCandidate(msg.candidate));
        } catch (err) {
            console.error('添加 ICE 候选失败:', err);
        }
    }

    // 对等方离开
    function onPeerLeft(peerId) {
        closePeer(peerId);
        updateVoicePeersUI();
    }

    function closePeer(peerId) {
        const peer = peers[peerId];
        if (!peer) return;

        if (peer.pc) {
            peer.pc.close();
        }
        if (peer.audioEl) {
            peer.audioEl.srcObject = null;
            peer.audioEl.remove();
        }
        delete peers[peerId];
    }

    // ===== 音频分析（说话检测） =====
    function setupAudioAnalysis(peerId, stream) {
        try {
            const audioCtx = new (window.AudioContext || window.webkitAudioContext)();
            const source = audioCtx.createMediaStreamSource(stream);
            const analyser = audioCtx.createAnalyser();
            analyser.fftSize = 512;
            source.connect(analyser);

            const dataArray = new Uint8Array(analyser.frequencyBinCount);

            function check() {
                if (!peers[peerId]) return;
                analyser.getByteFrequencyData(dataArray);
                const avg = dataArray.reduce((a, b) => a + b, 0) / dataArray.length;
                const speaking = avg > 15;

                if (peers[peerId].speaking !== speaking) {
                    peers[peerId].speaking = speaking;
                    updateVoicePeersUI();
                }

                requestAnimationFrame(check);
            }
            check();
        } catch (e) {
            // AudioContext 可能不支持
        }
    }

    // ===== UI 更新 =====
    function updateVoicePeersUI() {
        voicePeersDiv.innerHTML = '';

        // 自己
        const myDiv = document.createElement('div');
        myDiv.className = 'voice-peer';
        myDiv.innerHTML = `<span>🎤</span><span>我${isMuted ? ' (已静音)' : ''}</span>`;
        voicePeersDiv.appendChild(myDiv);

        // 其他对等方
        Object.keys(peers).forEach(peerId => {
            const peer = peers[peerId];
            const div = document.createElement('div');
            div.className = 'voice-peer';
            div.innerHTML = `
                <span class="${peer.speaking ? 'speaking' : ''}">
                    ${peer.speaking ? '🔊' : '🔈'}
                </span>
                <span>${escapeHtml(peer.name || '未知')}</span>
            `;
            voicePeersDiv.appendChild(div);
        });
    }

    // ===== 信令发送 =====
    function sendSignal(data) {
        if (window.gameWS) {
            window.gameWS.send(data);
        }
    }

    function escapeHtml(str) {
        const div = document.createElement('div');
        div.textContent = str || '';
        return div.innerHTML;
    }

    // 页面卸载时清理
    window.addEventListener('beforeunload', () => {
        if (isInVoice) {
            leaveVoice();
        }
    });
})();
