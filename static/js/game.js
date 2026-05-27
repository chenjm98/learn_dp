// ===== 游戏页面逻辑 =====
// 使用固定逻辑分辨率 (1200x600) + JS ResizeObserver 等比缩放

(function () {
    // ===== 声效系统（Web Audio API 合成音效 - 柔和版） =====
    const SFX = (function() {
        let ctx = null;

        function getCtx() {
            if (!ctx) {
                ctx = new (window.AudioContext || window.webkitAudioContext)();
            }
            if (ctx.state === 'suspended') {
                ctx.resume();
            }
            return ctx;
        }

        function playTone(freq, duration, type, vol, decay) {
            try {
                const ac = getCtx();
                const osc = ac.createOscillator();
                const gain = ac.createGain();
                const filter = ac.createBiquadFilter();
                filter.type = 'lowpass';
                filter.frequency.setValueAtTime(Math.min(freq * 3, 4000), ac.currentTime);
                filter.Q.setValueAtTime(0.5, ac.currentTime);
                osc.type = type || 'sine';
                osc.frequency.setValueAtTime(freq, ac.currentTime);
                gain.gain.setValueAtTime(vol || 0.08, ac.currentTime);
                gain.gain.exponentialRampToValueAtTime(0.001, ac.currentTime + (decay || duration));
                osc.connect(filter);
                filter.connect(gain);
                gain.connect(ac.destination);
                osc.start(ac.currentTime);
                osc.stop(ac.currentTime + duration);
            } catch(e) { }
        }

        function playNoise(duration, vol, freqCenter) {
            try {
                const ac = getCtx();
                const bufferSize = ac.sampleRate * duration;
                const buffer = ac.createBuffer(1, bufferSize, ac.sampleRate);
                const data = buffer.getChannelData(0);
                for (let i = 0; i < bufferSize; i++) {
                    data[i] = (Math.random() * 2 - 1) * 0.3;
                }
                const source = ac.createBufferSource();
                source.buffer = buffer;
                const filter = ac.createBiquadFilter();
                filter.type = 'bandpass';
                filter.frequency.setValueAtTime(freqCenter || 1500, ac.currentTime);
                filter.Q.setValueAtTime(1.2, ac.currentTime);
                const gain = ac.createGain();
                gain.gain.setValueAtTime(vol || 0.04, ac.currentTime);
                gain.gain.exponentialRampToValueAtTime(0.001, ac.currentTime + duration);
                source.connect(filter);
                filter.connect(gain);
                gain.connect(ac.destination);
                source.start(ac.currentTime);
            } catch(e) { }
        }

        return {
            deal() { playNoise(0.06, 0.05, 1200); setTimeout(() => playNoise(0.05, 0.04, 1400), 70); },
            flip() { playNoise(0.08, 0.05, 1000); playTone(440, 0.06, 'sine', 0.03, 0.06); },
            chips() {
                playTone(1200, 0.05, 'triangle', 0.04, 0.05);
                setTimeout(() => playTone(1600, 0.04, 'triangle', 0.03, 0.04), 40);
                setTimeout(() => playTone(1400, 0.04, 'triangle', 0.025, 0.04), 70);
            },
            check() { playTone(400, 0.08, 'sine', 0.05, 0.08); },
            fold() { playTone(220, 0.12, 'sine', 0.04, 0.12); },
            allIn() {
                playTone(330, 0.12, 'triangle', 0.04, 0.12);
                setTimeout(() => playTone(440, 0.12, 'triangle', 0.04, 0.12), 100);
                setTimeout(() => playTone(550, 0.15, 'triangle', 0.05, 0.15), 200);
            },
            win() {
                playTone(392, 0.25, 'sine', 0.06, 0.25);
                setTimeout(() => playTone(494, 0.25, 'sine', 0.06, 0.25), 120);
                setTimeout(() => playTone(587, 0.3, 'sine', 0.07, 0.3), 240);
                setTimeout(() => playTone(784, 0.4, 'sine', 0.06, 0.4), 400);
            },
            click() { playTone(600, 0.04, 'sine', 0.03, 0.04); },
            myTurn() {
                playTone(520, 0.1, 'sine', 0.05, 0.1);
                setTimeout(() => playTone(650, 0.12, 'sine', 0.05, 0.12), 130);
            },
            showdown() {
                playNoise(0.1, 0.04, 1000);
                setTimeout(() => playTone(440, 0.15, 'sine', 0.04, 0.15), 100);
                setTimeout(() => playTone(550, 0.15, 'sine', 0.04, 0.15), 200);
            }
        };
    })();

    const wsProtocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    let ws = null;
    let myPlayerId = null;
    let ownerId = null;
    let roomId = sessionStorage.getItem('dp_roomId');
    let roomName = sessionStorage.getItem('dp_roomName') || '房间';
    let playerName = sessionStorage.getItem('dp_playerName') || localStorage.getItem('dp_playerName');
    let gameState = null;
    let prevGameState = null;
    let isReady = false;

    if (!roomId || !playerName) {
        window.location.href = '/';
        return;
    }

    // DOM Elements
    const roomNameEl = document.getElementById('roomName');
    const roomIdDisplayEl = document.getElementById('roomIdDisplay');
    const copyRoomIdBtn = document.getElementById('copyRoomIdBtn');
    const gamePhaseEl = document.getElementById('gamePhase');
    const communityCardsEl = document.getElementById('communityCards');
    const potAmountEl = document.getElementById('potAmount');
    const potDisplayEl = document.getElementById('potDisplay');
    const potAreaEl = document.getElementById('potArea');
    const sidePotsVisualEl = document.getElementById('sidePotsVisual');
    const seatsEl = document.getElementById('seats');
    const actionArea = document.getElementById('actionArea');
    const myHandEl = document.getElementById('myHand');
    const actionButtonsEl = document.getElementById('actionButtons');
    const raiseControl = document.getElementById('raiseControl');
    const raiseSlider = document.getElementById('raiseSlider');
    const raiseInput = document.getElementById('raiseInput');
    const raiseConfirmBtn = document.getElementById('raiseConfirmBtn');
    const readyBtn = document.getElementById('readyBtn');
    const startBtn = document.getElementById('startBtn');
    const nextRoundBtn = document.getElementById('nextRoundBtn');
    const bottomBar = document.getElementById('bottomBar');
    const tableWaitHint = document.getElementById('tableWaitHint');
    const showdownInfoHost = document.getElementById('showdownInfoHost');
    const leaveBtn = document.getElementById('leaveBtn');
    const actionToast = document.getElementById('actionToast');
    const chatToggle = document.getElementById('chatToggle');
    const chatContent = document.getElementById('chatContent');
    const chatMessages = document.getElementById('chatMessages');
    const chatInput = document.getElementById('chatInput');
    const chatSendBtn = document.getElementById('chatSendBtn');
    const buyinOverlay = document.getElementById('buyinOverlay');
    const buyinStats = document.getElementById('buyinStats');
    const buyinPresets = document.getElementById('buyinPresets');
    const buyinAmount = document.getElementById('buyinAmount');
    const buyinConfirmBtn = document.getElementById('buyinConfirmBtn');
    const buyinCancelBtn = document.getElementById('buyinCancelBtn');

    roomNameEl.textContent = roomName;
    roomIdDisplayEl.textContent = `ID: ${roomId}`;

    // ===== 牌桌缩放引擎 (ResizeObserver) =====
    const tableArea = document.getElementById('tableArea');
    const tableWrapper = document.getElementById('pokerTableWrapper');

    if (tableArea && tableWrapper) {
        const resizeObserver = new ResizeObserver(entries => {
            for (let entry of entries) {
                const { width, height } = entry.contentRect;
                // 计算等比缩放系数，留出 4% 左右的安全边距
                const scale = Math.min(width / 1200, height / 600) * 0.96;
                // 强制中心缩放
                tableWrapper.style.transform = `translate(-50%, -50%) scale(${scale})`;
            }
        });
        resizeObserver.observe(tableArea);
    }

    // 复制房间ID
    copyRoomIdBtn.addEventListener('click', () => {
        navigator.clipboard.writeText(roomId).then(() => {
            copyRoomIdBtn.textContent = '✅';
            setTimeout(() => { copyRoomIdBtn.textContent = '复制房号'; }, 1500);
        }).catch(() => {
            const ta = document.createElement('textarea');
            ta.value = roomId;
            document.body.appendChild(ta);
            ta.select();
            document.execCommand('copy');
            document.body.removeChild(ta);
            copyRoomIdBtn.textContent = '✅';
            setTimeout(() => { copyRoomIdBtn.textContent = '复制房号'; }, 1500);
        });
    });

    // WebSocket 连接
    let isPageUnloading = false;
    window.addEventListener('beforeunload', () => { isPageUnloading = true; });

    function connectWS() {
        ws = new WebSocket(`${wsProtocol}//${location.host}/ws`);
        ws.onopen = () => {
            console.log('游戏 WebSocket 已连接');
            const existingPlayerId = sessionStorage.getItem('dp_playerId');
            send({
                type: 'join_room',
                playerName: playerName,
                roomId: roomId,
                playerId: existingPlayerId || '',
            });
        };
        ws.onmessage = (event) => {
            const msg = JSON.parse(event.data);
            handleMessage(msg);
        };
        ws.onclose = () => {
            if (isPageUnloading) return;
            addChatSystem('⚠️ 连接断开，正在重连...');
            setTimeout(connectWS, 3000);
        };
        ws.onerror = (err) => console.error('WebSocket 错误:', err);
    }

    function send(data) {
        if (ws && ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify(data));
        }
    }
    window.gameWS = { send };

    function handleMessage(msg) {
        switch (msg.type) {
            case 'room_joined':
                myPlayerId = msg.playerId;
                ownerId = msg.ownerId || null;
                sessionStorage.setItem('dp_playerId', myPlayerId);
                if (msg.roomName) {
                    roomName = msg.roomName;
                    roomNameEl.textContent = roomName;
                    sessionStorage.setItem('dp_roomName', roomName);
                }
                addChatSystem('✅ 已加入房间');
                if (window.voiceModule) window.voiceModule.setPlayerId(myPlayerId);
                break;
            case 'game_state':
                prevGameState = gameState;
                gameState = msg.state;
                renderGameState();
                break;
            case 'player_joined': addChatSystem(`${msg.player} 加入了房间`); break;
            case 'player_left': addChatSystem(`${msg.player} 离开了房间`); break;
            case 'player_buyin': addChatSystem(`💰 ${msg.player} 买入了 ${msg.amount} 筹码`); break;
            case 'chat': addChatMessage(msg.sender, msg.message); break;
            case 'room_left': window.location.href = '/'; break;
            case 'error':
                showToast('❌ ' + msg.error);
                if (msg.error === '房间不存在') setTimeout(() => { window.location.href = '/'; }, 2000);
                break;
            case 'analysis_result':
                handleAnalysisResult(msg);
                break;
            case 'voice_peer_joined':
            case 'voice_peer_left':
            case 'voice_offer':
            case 'voice_answer':
            case 'voice_ice_candidate':
                if (window.voiceModule) window.voiceModule.handleSignal(msg);
                break;
        }
    }

    function renderGameState() {
        if (!gameState) return;
        const state = gameState;

        // 声效
        if (prevGameState) {
            const justStarted = state.roundStarted && !prevGameState.roundStarted;
            const newCommunity = (state.community || []).length;
            const prevCommunity = (prevGameState.community || []).length;
            const justShowdown = state.phase === 5 && prevGameState.phase !== 5;
            const potChanged = (state.pot || 0) !== (prevGameState.pot || 0) && (state.pot || 0) > 0;
            const isMyTurn = state.currentPlayerID === myPlayerId && state.roundStarted;
            const wasMyTurn = prevGameState.currentPlayerID === myPlayerId && prevGameState.roundStarted;

            if (justStarted) { 
                SFX.deal(); setTimeout(() => SFX.deal(), 150); 
                const dealerFig = document.querySelector('.dealer-figure');
                if (dealerFig) {
                    dealerFig.classList.add('dealing');
                    setTimeout(() => dealerFig.classList.remove('dealing'), 600);
                }
            }
            if (newCommunity > prevCommunity && !justStarted) {
                for (let i = 0; i < newCommunity - prevCommunity; i++) {
                    setTimeout(() => SFX.flip(), i * 150);
                }
            }
            if (justShowdown) { SFX.showdown(); setTimeout(() => SFX.win(), 600); }
            if (potChanged && !justStarted && !justShowdown) SFX.chips();
            if (isMyTurn && !wasMyTurn) SFX.myTurn();
        }

        if (state.ownerId) ownerId = state.ownerId;
        gamePhaseEl.textContent = state.phaseName || '等待中';

        // 底池 & 边池可视化
        const newPot = state.pot || 0;
        const sidePots = state.sidePots || [];
        const isShowdown = state.phase === 5;
        const hasSidePots = sidePots.length > 1;

        // 更新主池金额
        potAmountEl.textContent = newPot;
        potAreaEl.style.display = (newPot > 0 || state.roundStarted) ? 'flex' : 'none';

        // 主池标签
        if (hasSidePots) {
            potDisplayEl.querySelector('.pot-label').textContent = '总底池';
        } else {
            potDisplayEl.querySelector('.pot-label').textContent = '底池';
        }

        // 渲染边池可视化
        renderSidePots(sidePots, state);

        if (prevGameState && newPot !== prevGameState.pot && newPot > 0) {
            potAmountEl.classList.remove('pot-collect-anim');
            void potAmountEl.offsetWidth;
            potAmountEl.classList.add('pot-collect-anim');
        }

        renderCommunityCards(state.community || []);
        renderSeats(state.players || []);
        renderActions(state);
        renderBottomBar(state);
        renderShowdownInfo(state);

        if (state.lastAction && state.lastActorId && prevGameState && state.phase !== 5) {
            const actorName = (state.players || []).find(p => p.id === state.lastActorId)?.name || '';
            if (state.lastActorId !== myPlayerId) {
                showToast(`${actorName}: ${state.lastAction}`);
            }
        }

        // AI 顾问：自动请求分析（阶段变化或轮到自己时）
        if (aiPanelOpen && state.roundStarted && state.phase !== 5) {
            const phaseChanged = !prevGameState || state.phase !== prevGameState.phase;
            const myTurnNow = state.currentPlayerID === myPlayerId;
            const wasMyTurn = prevGameState && prevGameState.currentPlayerID === myPlayerId;
            if (phaseChanged || (myTurnNow && !wasMyTurn)) {
                requestAIAnalysis();
            }
        }
    }

    // 边池可视化颜色方案
    const SIDE_POT_COLORS = [
        { bg: 'rgba(255, 215, 0, 0.15)', border: 'rgba(255, 215, 0, 0.5)', text: '#FFD700', glow: 'rgba(255, 215, 0, 0.3)' },     // 金色 - 主池
        { bg: 'rgba(124, 58, 237, 0.2)', border: 'rgba(124, 58, 237, 0.5)', text: '#A78BFA', glow: 'rgba(124, 58, 237, 0.3)' },    // 紫色 - 边池1
        { bg: 'rgba(34, 197, 94, 0.2)', border: 'rgba(34, 197, 94, 0.5)', text: '#4ADE80', glow: 'rgba(34, 197, 94, 0.3)' },       // 绿色 - 边池2
        { bg: 'rgba(244, 63, 94, 0.2)', border: 'rgba(244, 63, 94, 0.5)', text: '#FB7185', glow: 'rgba(244, 63, 94, 0.3)' },       // 玫红 - 边池3
        { bg: 'rgba(59, 130, 246, 0.2)', border: 'rgba(59, 130, 246, 0.5)', text: '#60A5FA', glow: 'rgba(59, 130, 246, 0.3)' },     // 蓝色 - 边池4
    ];

    function renderSidePots(sidePots, state) {
        sidePotsVisualEl.innerHTML = '';
        if (!sidePots || sidePots.length <= 1) {
            sidePotsVisualEl.style.display = 'none';
            return;
        }

        sidePotsVisualEl.style.display = 'flex';
        const isShowdown = state.phase === 5;
        const players = state.players || [];
        const evaluations = state.evaluations || [];

        sidePots.forEach((sp, i) => {
            const color = SIDE_POT_COLORS[i % SIDE_POT_COLORS.length];
            const potName = i === 0 ? '主池' : `边池${i}`;

            const potEl = document.createElement('div');
            potEl.className = 'side-pot-chip';
            if (isShowdown) potEl.classList.add('showdown');
            potEl.style.setProperty('--pot-bg', color.bg);
            potEl.style.setProperty('--pot-border', color.border);
            potEl.style.setProperty('--pot-text', color.text);
            potEl.style.setProperty('--pot-glow', color.glow);

            // 池名称
            const nameSpan = document.createElement('span');
            nameSpan.className = 'side-pot-name';
            nameSpan.textContent = potName;

            // 金额
            const amountSpan = document.createElement('span');
            amountSpan.className = 'side-pot-amount';
            amountSpan.textContent = sp.amount;

            // 参与人数指示器
            const playersSpan = document.createElement('span');
            playersSpan.className = 'side-pot-players';
            const eligibleNames = (sp.playerIds || []).map(pid => {
                const p = players.find(pl => pl.id === pid);
                return p ? p.name : '';
            }).filter(n => n);
            playersSpan.textContent = `${eligibleNames.length}人`;
            playersSpan.title = `参与者: ${eligibleNames.join(', ')}`;

            potEl.appendChild(nameSpan);
            potEl.appendChild(amountSpan);
            potEl.appendChild(playersSpan);

            // 摊牌阶段：标记该池赢家
            if (isShowdown && evaluations.length > 0) {
                // 找出本池有资格的玩家中牌力最大的
                let bestScore = 0;
                let potWinnerNames = [];
                for (const pid of (sp.playerIds || [])) {
                    const ev = evaluations.find(e => e.playerId === pid);
                    if (ev) {
                        if (ev.score > bestScore) {
                            bestScore = ev.score;
                            potWinnerNames = [ev.name];
                        } else if (ev.score === bestScore) {
                            potWinnerNames.push(ev.name);
                        }
                    }
                }
                if (potWinnerNames.length > 0) {
                    potEl.classList.add('winner');
                    const winnerTag = document.createElement('span');
                    winnerTag.className = 'side-pot-winner';
                    winnerTag.textContent = '👑 ' + potWinnerNames.join(', ');
                    potEl.appendChild(winnerTag);
                }
            }

            // 入场动画延迟
            potEl.style.animationDelay = `${i * 0.1}s`;
            sidePotsVisualEl.appendChild(potEl);
        });
    }

    function renderCommunityCards(cards) {
        const prevCards = (prevGameState && prevGameState.community) || [];
        const newCardCount = cards.length - prevCards.length;

        communityCardsEl.innerHTML = '';
        for (let i = 0; i < 5; i++) {
            if (i < cards.length) {
                const cardEl = createCardElement(cards[i]);
                if (i >= prevCards.length && newCardCount > 0) {
                    cardEl.classList.add('card-flip-anim');
                    cardEl.style.animationDelay = `${(i - prevCards.length) * 0.2}s`;
                }
                communityCardsEl.appendChild(cardEl);
            } else if (gameState && gameState.roundStarted) {
                const placeholder = createFaceDownCard();
                placeholder.style.opacity = '0.3';
                communityCardsEl.appendChild(placeholder);
            }
        }
    }

    function createCardElement(card, small = false) {
        const div = document.createElement('div');
        const isRed = card.suit === 'hearts' || card.suit === 'diamonds';
        div.className = `poker-card ${isRed ? 'red' : 'black'} ${small ? 'small' : ''}`;
        const suitSymbol = getSuitSymbol(card.suit);
        const rankStr = getRankStr(card.rank);
        div.innerHTML = `
            <span class="card-corner">${rankStr}<br>${suitSymbol}</span>
            <span class="card-center">${suitSymbol}</span>
            <span class="card-corner-br">${rankStr}<br>${suitSymbol}</span>
        `;
        return div;
    }

    function createFaceDownCard(small = false) {
        const div = document.createElement('div');
        div.className = `poker-card face-down ${small ? 'small' : ''}`;
        return div;
    }

    function getSuitSymbol(suit) {
        const map = { spades: '♠', hearts: '♥', diamonds: '♦', clubs: '♣' };
        return map[suit] || '?';
    }

    function getRankStr(rank) {
        const map = { 14: 'A', 13: 'K', 12: 'Q', 11: 'J' };
        return map[rank] || String(rank);
    }

    // 绝对坐标系 (1200x600) 中的座位预设位置
    const P = {
        bottom: { left: '600px', top: '510px', transform: 'translate(-50%, -50%)', layout: 'left' },
        top: { left: '600px', top: '90px', transform: 'translate(-50%, -50%)', layout: 'right' },
        left: { left: '100px', top: '300px', transform: 'translate(-50%, -50%)', layout: 'left' },
        right: { left: '1100px', top: '300px', transform: 'translate(-50%, -50%)', layout: 'right' },
        topLeft: { left: '180px', top: '140px', transform: 'translate(-50%, -50%)', layout: 'left' },
        topRight: { left: '1020px', top: '140px', transform: 'translate(-50%, -50%)', layout: 'right' },
        bottomLeft: { left: '180px', top: '460px', transform: 'translate(-50%, -50%)', layout: 'left' },
        bottomRight: { left: '1020px', top: '460px', transform: 'translate(-50%, -50%)', layout: 'right' },
        topCenterLeft: { left: '420px', top: '90px', transform: 'translate(-50%, -50%)', layout: 'left' },
        topCenterRight: { left: '780px', top: '90px', transform: 'translate(-50%, -50%)', layout: 'right' },
    };

    const seatLayoutPresets = {
        2: [P.bottom, P.topCenterLeft],
        3: [P.bottom, P.topLeft, P.topRight],
        4: [P.bottom, P.left, P.topCenterRight, P.right],
        5: [P.bottom, P.left, P.topLeft, P.topRight, P.right],
        6: [P.bottom, P.bottomLeft, P.topLeft, P.topRight, P.bottomRight, P.topCenterRight],
        7: [P.bottom, P.bottomLeft, P.left, P.topLeft, P.topRight, P.right, P.bottomRight],
        8: [P.bottom, P.bottomLeft, P.left, P.topLeft, P.topCenterLeft, P.topCenterRight, P.right, P.bottomRight],
        9: [P.bottom, P.bottomLeft, P.left, P.topLeft, P.topCenterLeft, P.topCenterRight, P.topRight, P.right, P.bottomRight],
    };

    function getSeatLayout(totalPlayers, visualPos) {
        const normalizedCount = Math.min(Math.max(totalPlayers, 2), 9);
        const preset = seatLayoutPresets[normalizedCount] || seatLayoutPresets[9];
        return preset[visualPos] || seatLayoutPresets[9][visualPos] || seatLayoutPresets[9][0];
    }

    function applySeatLayout(seat, layout) {
        seat.dataset.layout = layout.layout;
        seat.style.left = layout.left;
        seat.style.top = layout.top;
        seat.style.transform = layout.transform;
    }

    function renderSeats(players) {
        const isShowdown = gameState.phase === 5;
        const justStarted = gameState.roundStarted && (!prevGameState || !prevGameState.roundStarted);
        const justShowdown = isShowdown && prevGameState && prevGameState.phase !== 5;
        const justFolded = prevGameState && prevGameState.players;
        const justAllIn = prevGameState && prevGameState.players;

        // 荷官的大致坐标
        const dealerX = 600;
        const dealerY = 60;

        let winnerIds = new Set();
        if (isShowdown && gameState.winnerIds && gameState.winnerIds.length > 0) {
            for (const wid of gameState.winnerIds) winnerIds.add(wid);
        }

        const myIndex = players.findIndex(p => p.id === myPlayerId);
        const totalPlayers = players.length;

        seatsEl.innerHTML = '';
        players.forEach((player, idx) => {
            const isMe = player.id === myPlayerId;
            const isActive = gameState.currentPlayerID === player.id && gameState.roundStarted;
            const visualPos = myIndex >= 0 ? (idx - myIndex + totalPlayers) % totalPlayers : idx;

            // 检测是否刚弃牌
            const prevPlayer = prevGameState && prevGameState.players ? prevGameState.players.find(p => p.id === player.id) : null;
            const justDidFold = prevPlayer && !prevPlayer.folded && player.folded;
            const justDidAllIn = prevPlayer && !prevPlayer.allIn && player.allIn;

            const seat = document.createElement('div');
            seat.className = 'seat';
            
            const layout = getSeatLayout(totalPlayers, visualPos);
            applySeatLayout(seat, layout);
            
            const destX = parseInt(layout.left);
            const destY = parseInt(layout.top);

            if (isActive) seat.classList.add('active');
            if (player.folded) seat.classList.add('folded');
            if (player.isDealer) seat.classList.add('dealer');
            if (isShowdown && winnerIds.has(player.id)) seat.classList.add('winner');

            const cardsDiv = document.createElement('div');
            cardsDiv.className = 'seat-cards' + (isMe ? ' my-cards' : '');

            // 弃牌动画
            if (justDidFold) {
                cardsDiv.classList.add('fold-anim');
            }

            if (player.hand && player.hand.length > 0) {
                player.hand.forEach((c, cardIdx) => {
                    const cardEl = createCardElement(c, !isMe);
                    // 发牌动画 - 自己的牌
                    if (justStarted && isMe) {
                        cardEl.classList.add('card-deal-anim');
                        cardEl.style.setProperty('--startX', `${dealerX - destX}px`);
                        cardEl.style.setProperty('--startY', `${dealerY - destY}px`);
                        cardEl.style.animationDelay = `${cardIdx * 0.2}s`;
                    }
                    // 摊牌动画 - 其他人的牌
                    if (justShowdown && !isMe && !player.folded) {
                        cardEl.classList.add('card-showdown-anim');
                        cardEl.style.animationDelay = `${idx * 0.25 + cardIdx * 0.12}s`;
                    }
                    // 摊牌动画 - 自己的牌
                    if (justShowdown && isMe && !player.folded) {
                        cardEl.classList.add('card-showdown-anim');
                        cardEl.style.animationDelay = `${cardIdx * 0.12}s`;
                    }
                    cardsDiv.appendChild(cardEl);
                });
            } else if (player.hasCards && !player.folded) {
                for (let ci = 0; ci < 2; ci++) {
                    const fd = createFaceDownCard(!isMe);
                    // 发牌动画 - 其他人的牌（牌背）
                    if (justStarted) {
                        fd.classList.add(isMe ? 'card-deal-anim' : 'card-deal-other-anim');
                        fd.style.setProperty('--startX', `${dealerX - destX}px`);
                        fd.style.setProperty('--startY', `${dealerY - destY}px`);
                        fd.style.animationDelay = `${idx * 0.15 + ci * 0.1}s`;
                    }
                    cardsDiv.appendChild(fd);
                }
            }

            const avatarDiv = document.createElement('div');
            avatarDiv.className = 'seat-avatar';
            if (player.isBot) avatarDiv.classList.add('seat-bot-avatar');
            avatarDiv.textContent = player.isBot ? '🤖' : player.name.charAt(0).toUpperCase();

            // 行动者指示标签
            if (isActive) {
                const turnTag = document.createElement('span');
                turnTag.className = 'seat-turn-indicator';
                turnTag.textContent = '⏳';
                avatarDiv.appendChild(turnTag);
            }

            // All-In 脉冲效果
            if (justDidAllIn) {
                avatarDiv.classList.add('allin-pulse-anim');
            }

            const infoDiv = document.createElement('div');
            infoDiv.className = 'seat-info';

            const nameSpan = document.createElement('span');
            nameSpan.className = 'seat-name';
            nameSpan.textContent = player.name + (isMe ? ' (我)' : '');
            infoDiv.appendChild(nameSpan);

            // 机器人徽章
            if (player.isBot) {
                const botBadge = document.createElement('span');
                botBadge.className = 'seat-bot-badge';
                botBadge.textContent = player.botStyleName || 'AI';
                infoDiv.appendChild(botBadge);
            }

            const chipsSpan = document.createElement('span');
            chipsSpan.className = 'seat-chips';
            if (player.chips <= 0 && !gameState.roundStarted) {
                chipsSpan.textContent = '💸 无筹码';
                chipsSpan.style.color = '#FB7185';
            } else {
                chipsSpan.textContent = '💰 ' + player.chips;
            }
            infoDiv.appendChild(chipsSpan);

            // 盈亏指标（买入次数 > 0 时显示）
            if (player.buyInCount > 0 && !gameState.roundStarted) {
                const profit = player.profit || 0;
                if (profit !== 0) {
                    const profitSpan = document.createElement('span');
                    profitSpan.className = 'seat-profit';
                    const sign = profit > 0 ? '+' : '';
                    profitSpan.textContent = `${sign}${profit}`;
                    profitSpan.style.color = profit >= 0 ? '#4ADE80' : '#FB7185';
                    infoDiv.appendChild(profitSpan);
                }
            }

            if (player.bet > 0) {
                const betSpan = document.createElement('span');
                betSpan.className = 'seat-bet';
                // 如果刚下注，给筹码弹跳动画
                const prevBet = prevPlayer ? (prevPlayer.bet || 0) : 0;
                if (prevBet !== player.bet) {
                    betSpan.classList.add('chip-bounce-anim');
                }
                betSpan.textContent = '下注: ' + player.bet;
                infoDiv.appendChild(betSpan);
            } else if (player.totalBet > 0 && gameState.roundStarted) {
                const betSpan = document.createElement('span');
                betSpan.className = 'seat-bet';
                betSpan.textContent = '已投: ' + player.totalBet;
                infoDiv.appendChild(betSpan);
            }

            if (!gameState.roundStarted && !isShowdown && player.isReady) {
                const s = document.createElement('span');
                s.className = 'seat-ready';
                s.textContent = '✅ 已准备';
                infoDiv.appendChild(s);
            }
            if (player.allIn) {
                const s = document.createElement('span');
                s.className = 'seat-allin';
                s.textContent = 'ALL IN';
                infoDiv.appendChild(s);
            }
            if (player.folded) {
                const s = document.createElement('span');
                s.className = 'seat-ready';
                s.style.color = '#666';
                s.textContent = player.offline ? '已离线' : '已弃牌';
                infoDiv.appendChild(s);
            }
            if (isShowdown && gameState.evaluations) {
                const ev = gameState.evaluations.find(e => e.playerId === player.id);
                if (ev) {
                    const isWinner = winnerIds.has(player.id);
                    const shownHands = gameState.shownHands || [];
                    const isShown = shownHands.includes(player.id);
                    const s = document.createElement('span');
                    s.className = 'seat-ready';
                    s.style.fontWeight = '700';
                    if (isWinner) {
                        s.style.color = 'var(--gold)';
                    } else if (isShown && player.folded) {
                        s.style.color = '#A78BFA'; // 紫色表示主动亮牌
                    } else {
                        s.style.color = 'var(--text-secondary)';
                    }
                    s.textContent = ev.rankName + (isShown && player.folded ? ' (亮牌)' : '');
                    infoDiv.appendChild(s);
                }
            }

            const coreDiv = document.createElement('div');
            coreDiv.className = 'seat-core';
            coreDiv.appendChild(avatarDiv);
            coreDiv.appendChild(infoDiv);

            seat.appendChild(cardsDiv);
            seat.appendChild(coreDiv);

            // 机器人移除按钮（仅房主可见，且非游戏进行中）
            if (player.isBot && myPlayerId === ownerId && !gameState.roundStarted && gameState.phase !== 5) {
                const removeBtn = document.createElement('button');
                removeBtn.className = 'seat-bot-remove';
                removeBtn.textContent = '✕ 移除';
                removeBtn.addEventListener('click', (e) => {
                    e.stopPropagation();
                    SFX.click();
                    send({ type: 'remove_bot', botId: player.id });
                });
                seat.appendChild(removeBtn);
            }

            seatsEl.appendChild(seat);
        });
    }

    function renderActions(state) {
        const actions = state.availableActions;
        const isMyTurn = state.currentPlayerID === myPlayerId && state.roundStarted;
        const isShowdown = state.phase === 5;
        const me = (state.players || []).find(p => p.id === myPlayerId);
        const isFolded = me && me.folded;
        const isAllIn = me && me.allIn;

        raiseControl.style.display = 'none';
        myHandEl.style.display = 'none';
        actionButtonsEl.innerHTML = '';

        if (!state.roundStarted && !isShowdown) {
            actionArea.style.display = 'none';
            tableWaitHint.style.display = 'flex';
            return;
        }

        tableWaitHint.style.display = 'none';

        if (isShowdown) {
            actionArea.style.display = 'none';
            return;
        }

        actionArea.style.display = 'flex';

        if (isFolded) {
            actionButtonsEl.innerHTML = '<div class="action-wait-hint">你已弃牌，等待本轮结束...</div>';
            return;
        }
        if (isAllIn) {
            actionButtonsEl.innerHTML = '<div class="action-wait-hint">你已 ALL IN，等待摊牌...</div>';
            return;
        }

        if (isMyTurn && actions && actions.length > 0) {
            let hasRaise = false;
            let raiseInfo = null;

            actions.forEach(act => {
                if (act.action === 3) { hasRaise = true; raiseInfo = act; }
                const btn = document.createElement('button');
                btn.className = `action-btn ${getActionClass(act.action)}`;
                btn.textContent = act.name;

                if (act.action === 3) {
                    btn.addEventListener('click', () => { SFX.click(); toggleRaiseControl(raiseInfo); });
                } else {
                    btn.addEventListener('click', () => {
                        if (act.action === 0) SFX.fold();
                        else if (act.action === 1) SFX.check();
                        else if (act.action === 2) SFX.chips();
                        else if (act.action === 4) SFX.allIn();
                        else SFX.click();
                        sendAction(act.action, act.amount || 0);
                    });
                }
                actionButtonsEl.appendChild(btn);
            });

            if (hasRaise && raiseInfo) {
                const minR = raiseInfo.minRaise || state.bigBlind;
                const maxR = raiseInfo.maxRaise || 1000;
                raiseSlider.min = minR; raiseSlider.max = maxR; raiseSlider.value = minR;
                raiseInput.min = minR; raiseInput.max = maxR; raiseInput.value = minR;
            }
        } else {
            const waitingName = (state.players || []).find(p => p.id === state.currentPlayerID)?.name || '对手';
            const defaultActions = [
                { name: '弃牌', cls: 'fold' }, { name: '过牌', cls: 'check' },
                { name: '跟注', cls: 'call' }, { name: '加注', cls: 'raise' }
            ];
            defaultActions.forEach(act => {
                const btn = document.createElement('button');
                btn.className = `action-btn ${act.cls} disabled`;
                btn.textContent = act.name;
                btn.disabled = true;
                actionButtonsEl.appendChild(btn);
            });
            const hint = document.createElement('div');
            hint.className = 'action-wait-hint';
            hint.innerHTML = `等待 <strong>${escapeHtml(waitingName)}</strong> 操作中<span class="dot-loading"><span></span><span></span><span></span></span>`;
            actionButtonsEl.appendChild(hint);
        }
    }

    function toggleRaiseControl(raiseInfo) {
        raiseControl.style.display = raiseControl.style.display === 'none' ? 'flex' : 'none';
        if (raiseControl.style.display === 'flex') updateRaiseBtnText();
    }

    function updateRaiseBtnText() {
        const val = parseInt(raiseInput.value) || 0;
        const me = (gameState && gameState.players || []).find(p => p.id === myPlayerId);
        if (me && val >= me.chips) {
            raiseConfirmBtn.textContent = 'ALL IN';
            raiseConfirmBtn.className = 'btn btn-danger raise-confirm-anim allin-pulse-anim';
        } else {
            raiseConfirmBtn.textContent = '确认加注';
            raiseConfirmBtn.className = 'btn btn-warning raise-confirm-anim';
        }
    }

    raiseSlider.addEventListener('input', () => { raiseInput.value = raiseSlider.value; updateRaiseBtnText(); });
    raiseInput.addEventListener('input', () => { raiseSlider.value = raiseInput.value; updateRaiseBtnText(); });
    
    const raiseMinusBtn = document.getElementById('raiseMinusBtn');
    const raisePlusBtn = document.getElementById('raisePlusBtn');
    if (raiseMinusBtn) raiseMinusBtn.addEventListener('click', () => {
        raiseInput.value = Math.max(parseInt(raiseInput.min) || 0, parseInt(raiseInput.value) - 10);
        raiseSlider.value = raiseInput.value;
        updateRaiseBtnText();
        SFX.click();
    });
    if (raisePlusBtn) raisePlusBtn.addEventListener('click', () => {
        raiseInput.value = Math.min(parseInt(raiseInput.max) || 1000, parseInt(raiseInput.value) + 10);
        raiseSlider.value = raiseInput.value;
        updateRaiseBtnText();
        SFX.click();
    });

    const btnRaiseHalfPot = document.getElementById('btnRaiseHalfPot');
    const btnRaisePot = document.getElementById('btnRaisePot');
    if (btnRaiseHalfPot) btnRaiseHalfPot.addEventListener('click', () => {
        if (gameState) {
            const pot = gameState.pot || 0;
            const target = Math.max(parseInt(raiseInput.min) || 0, Math.min(parseInt(raiseInput.max) || 1000, Math.floor(pot / 2)));
            raiseInput.value = target;
            raiseSlider.value = target;
            updateRaiseBtnText();
            SFX.click();
        }
    });
    if (btnRaisePot) btnRaisePot.addEventListener('click', () => {
        if (gameState) {
            const pot = gameState.pot || 0;
            const target = Math.max(parseInt(raiseInput.min) || 0, Math.min(parseInt(raiseInput.max) || 1000, pot));
            raiseInput.value = target;
            raiseSlider.value = target;
            updateRaiseBtnText();
            SFX.click();
        }
    });

    raiseConfirmBtn.addEventListener('click', () => {
        const amount = parseInt(raiseInput.value) || 0;
        SFX.chips();
        sendAction(3, amount);
        raiseControl.style.display = 'none';
    });

    function sendAction(action, amount) {
        send({ type: 'action', action: action, amount: amount });
    }

    function getActionClass(action) {
        const map = { 0: 'fold', 1: 'check', 2: 'call', 3: 'raise', 4: 'allin' };
        return map[action] || '';
    }

    function renderBottomBar(state) {
        if (state.roundStarted || state.phase === 5) {
            bottomBar.style.display = 'none';
            return;
        }

        bottomBar.style.display = 'flex';
        readyBtn.style.display = 'none';
        startBtn.style.display = 'none';
        nextRoundBtn.style.display = 'none';

        const me = (state.players || []).find(p => p.id === myPlayerId);
        if (me) isReady = me.isReady;

        // 筹码为 0 时显示买入按钮
        if (me && me.chips <= 0) {
            readyBtn.style.display = 'none';
            // 创建或更新买入按钮
            let buyinBtn = document.getElementById('bottomBuyinBtn');
            if (!buyinBtn) {
                buyinBtn = document.createElement('button');
                buyinBtn.id = 'bottomBuyinBtn';
                buyinBtn.className = 'btn btn-warning btn-large';
                buyinBtn.textContent = '💰 买入筹码';
                buyinBtn.addEventListener('click', () => {
                    SFX.click();
                    showBuyinModal(state);
                });
                bottomBar.appendChild(buyinBtn);
            }
            buyinBtn.style.display = 'inline-flex';
            return;
        } else {
            // 有筹码时隐藏买入按钮
            const buyinBtn = document.getElementById('bottomBuyinBtn');
            if (buyinBtn) buyinBtn.style.display = 'none';
        }

        readyBtn.style.display = 'inline-flex';
        readyBtn.textContent = isReady ? '取消准备' : '准备';
        readyBtn.className = isReady ? 'btn btn-secondary btn-large' : 'btn btn-primary btn-large';

        const allReady = (state.players || []).length >= 2 && (state.players || []).every(p => p.isReady);
        if (allReady && myPlayerId === ownerId) {
            startBtn.style.display = 'inline-flex';
        }

        // 添加 AI 对手按钮（房主可见，玩家少于 9 人时）
        let addBotBtn = document.getElementById('addBotBtn');
        if (myPlayerId === ownerId && (state.players || []).length < 9) {
            if (!addBotBtn) {
                addBotBtn = document.createElement('button');
                addBotBtn.id = 'addBotBtn';
                addBotBtn.className = 'btn btn-small add-bot-btn';
                addBotBtn.textContent = '🤖 添加AI对手';
                addBotBtn.addEventListener('click', () => {
                    SFX.click();
                    showBotModal();
                });
                bottomBar.appendChild(addBotBtn);
            }
            addBotBtn.style.display = 'inline-flex';
        } else if (addBotBtn) {
            addBotBtn.style.display = 'none';
        }
    }

    function renderShowdownInfo(state) {
        showdownInfoHost.innerHTML = '';
        if (state.phase !== 5) return;

        const bar = document.createElement('div');
        bar.className = 'showdown-info-bar';

        let resultHTML = '';
        if (state.lastAction) {
            resultHTML = `<span class="result-text">结算结果：${escapeHtml(state.lastAction)}</span>`;
        }

        // 如果有多个边池，不再在信息条重复显示（已由可视化展示）
        const sidePots = state.sidePots || [];
        let sidePotsHTML = '';
        if (sidePots.length > 1) {
            sidePotsHTML = `<span class="side-pots-summary">${sidePots.length}个池分别结算</span>`;
        }

        let evalHTML = '';
        if (state.evaluations && state.evaluations.length > 0) {
            evalHTML = '<span class="eval-list">';
            state.evaluations.forEach(ev => {
                evalHTML += `<span class="eval-tag">${escapeHtml(ev.name)}<span class="eval-rank-name">${escapeHtml(ev.rankName)}</span></span>`;
            });
            evalHTML += '</span>';
        }

        // 亮牌按钮逻辑
        const me = (state.players || []).find(p => p.id === myPlayerId);
        const shownHands = state.shownHands || [];
        const alreadyShown = shownHands.includes(myPlayerId);
        let showHandBtnHTML = '';

        if (me && !alreadyShown && me.hasCards) {
            // 摊牌阶段，所有有手牌且未亮牌的玩家都可以选择亮牌
            showHandBtnHTML = '<button class="btn btn-gold showdown-next-btn" id="showHandBtn">👁️ 亮牌</button>';
        }

        let nextBtnHTML = '';
        if (myPlayerId === ownerId && !state.roundStarted) {
            nextBtnHTML = '<button class="btn btn-primary showdown-next-btn" id="showdownNextBtn">下一局</button>';
        }

        // 筹码为 0 的玩家显示买入按钮
        let buyinBtnHTML = '';
        if (me && me.chips <= 0) {
            buyinBtnHTML = '<button class="btn btn-warning showdown-next-btn" id="showdownBuyinBtn">💰 买入</button>';
        }

        bar.innerHTML = resultHTML + sidePotsHTML + evalHTML + showHandBtnHTML + nextBtnHTML + buyinBtnHTML;
        showdownInfoHost.appendChild(bar);

        // 亮牌按钮事件
        const showHandBtn = document.getElementById('showHandBtn');
        if (showHandBtn) {
            showHandBtn.addEventListener('click', () => {
                SFX.click();
                send({ type: 'show_hand' });
            });
        }

        const showdownNextBtn = document.getElementById('showdownNextBtn');
        if (showdownNextBtn) {
            showdownNextBtn.addEventListener('click', () => {
                SFX.click();
                send({ type: 'next_round' });
            });
        }

        const showdownBuyinBtn = document.getElementById('showdownBuyinBtn');
        if (showdownBuyinBtn) {
            showdownBuyinBtn.addEventListener('click', () => {
                SFX.click();
                showBuyinModal(state);
            });
        }
    }

    readyBtn.addEventListener('click', () => { isReady = !isReady; SFX.click(); send({ type: 'ready', ready: isReady }); });
    startBtn.addEventListener('click', () => { SFX.click(); send({ type: 'start_game' }); });
    nextRoundBtn.addEventListener('click', () => { SFX.click(); send({ type: 'next_round' }); });

    // ===== 买入弹窗逻辑 =====
    function showBuyinModal(state) {
        const me = (state.players || []).find(p => p.id === myPlayerId);
        const defaultBuyIn = state.defaultBuyIn || 1000;

        // 更新统计信息
        if (me) {
            const profit = me.profit || 0;
            const profitColor = profit >= 0 ? '#4ADE80' : '#FB7185';
            const profitSign = profit >= 0 ? '+' : '';
            buyinStats.innerHTML = `
                <div class="buyin-stat-row">
                    <span>累计买入</span><span>${me.totalBuyIn || 0}</span>
                </div>
                <div class="buyin-stat-row">
                    <span>买入次数</span><span>${me.buyInCount || 0} 次</span>
                </div>
                <div class="buyin-stat-row">
                    <span>当前盈亏</span><span style="color:${profitColor};font-weight:700">${profitSign}${profit}</span>
                </div>
            `;
        }

        // 预设金额按钮
        const presets = [
            Math.floor(defaultBuyIn * 0.5),
            defaultBuyIn,
            Math.floor(defaultBuyIn * 2),
        ];
        buyinPresets.innerHTML = '';
        presets.forEach(val => {
            const btn = document.createElement('button');
            btn.className = 'buyin-preset-btn';
            btn.textContent = val;
            btn.addEventListener('click', () => {
                buyinAmount.value = val;
                // 高亮选中
                buyinPresets.querySelectorAll('.buyin-preset-btn').forEach(b => b.classList.remove('selected'));
                btn.classList.add('selected');
            });
            if (val === defaultBuyIn) btn.classList.add('selected');
            buyinPresets.appendChild(btn);
        });
        buyinAmount.value = defaultBuyIn;

        buyinOverlay.style.display = 'flex';
    }

    function hideBuyinModal() {
        buyinOverlay.style.display = 'none';
    }

    buyinConfirmBtn.addEventListener('click', () => {
        const amount = parseInt(buyinAmount.value) || 0;
        if (amount <= 0) {
            showToast('❌ 请输入有效的买入金额');
            return;
        }
        SFX.chips();
        send({ type: 'buy_in', amount: amount });
        hideBuyinModal();
    });

    buyinCancelBtn.addEventListener('click', () => {
        SFX.click();
        hideBuyinModal();
    });

    // 点击遮罩关闭
    buyinOverlay.addEventListener('click', (e) => {
        if (e.target === buyinOverlay) hideBuyinModal();
    });
    leaveBtn.addEventListener('click', () => {
        if (confirm('确定要离开房间吗？')) {
            send({ type: 'leave_room' });
            sessionStorage.removeItem('dp_roomId');
            sessionStorage.removeItem('dp_roomName');
            sessionStorage.removeItem('dp_playerId');
            window.location.href = '/';
        }
    });

    let chatOpen = false;
    chatToggle.addEventListener('click', () => {
        chatOpen = !chatOpen;
        chatContent.style.display = chatOpen ? 'flex' : 'none';
        if (chatOpen) chatInput.focus();
    });

    const emojiToggleBtn = document.getElementById('emojiToggleBtn');
    const quickMsgToggleBtn = document.getElementById('quickMsgToggleBtn');
    const chatToolbars = document.getElementById('chatToolbars');
    const emojiPicker = document.getElementById('emojiPicker');
    const quickMessages = document.getElementById('quickMessages');

    if (emojiToggleBtn) emojiToggleBtn.addEventListener('click', () => {
        SFX.click();
        chatToolbars.style.display = 'block';
        if (emojiPicker.style.display === 'block') {
            emojiPicker.style.display = 'none';
            chatToolbars.style.display = 'none';
        } else {
            emojiPicker.style.display = 'block';
            quickMessages.style.display = 'none';
        }
    });

    if (quickMsgToggleBtn) quickMsgToggleBtn.addEventListener('click', () => {
        SFX.click();
        chatToolbars.style.display = 'block';
        if (quickMessages.style.display === 'block') {
            quickMessages.style.display = 'none';
            chatToolbars.style.display = 'none';
        } else {
            quickMessages.style.display = 'block';
            emojiPicker.style.display = 'none';
        }
    });

    if (emojiPicker) emojiPicker.querySelectorAll('span').forEach(el => {
        el.addEventListener('click', () => {
            SFX.click();
            chatInput.value += el.textContent;
            emojiPicker.style.display = 'none';
            chatToolbars.style.display = 'none';
            chatInput.focus();
        });
    });

    let lastQuickMsgTime = 0;
    if (quickMessages) quickMessages.querySelectorAll('.quick-msg-item').forEach(el => {
        el.addEventListener('click', () => {
            SFX.click();
            const now = Date.now();
            if (now - lastQuickMsgTime < 3000) {
                showToast('❌ 发送太频繁，请稍后再试');
                return;
            }
            send({ type: 'chat', message: el.textContent });
            lastQuickMsgTime = now;
            quickMessages.style.display = 'none';
            chatToolbars.style.display = 'none';
        });
    });

    chatSendBtn.addEventListener('click', sendChat);
    chatInput.addEventListener('keydown', (e) => { if (e.key === 'Enter') sendChat(); });

    function sendChat() {
        const msg = chatInput.value.trim();
        if (!msg) return;
        send({ type: 'chat', message: msg });
        chatInput.value = '';
    }

    function addChatMessage(sender, message) {
        let isMe = false;
        if (gameState && gameState.players) {
            const me = gameState.players.find(p => p.id === myPlayerId);
            if (me && me.name === sender) isMe = true;
        }

        const div = document.createElement('div');
        div.className = `chat-msg ${isMe ? 'me' : 'other'}`;
        
        const now = new Date();
        const timeStr = `${now.getHours().toString().padStart(2, '0')}:${now.getMinutes().toString().padStart(2, '0')}`;
        
        div.innerHTML = `
            <span class="sender-info">${escapeHtml(sender)} ${timeStr}</span>
            <div class="bubble">${escapeHtml(message)}</div>
        `;
        chatMessages.appendChild(div);
        chatMessages.scrollTop = chatMessages.scrollHeight;
    }

    function addChatSystem(message) {
        const div = document.createElement('div');
        div.className = 'chat-msg system';
        
        const now = new Date();
        const timeStr = `${now.getHours().toString().padStart(2, '0')}:${now.getMinutes().toString().padStart(2, '0')}`;
        
        div.innerHTML = `
            <span class="sender-info">系统 ${timeStr}</span>
            <div class="bubble">${escapeHtml(message)}</div>
        `;
        chatMessages.appendChild(div);
        chatMessages.scrollTop = chatMessages.scrollHeight;
    }

    function showToast(message) {
        actionToast.textContent = message;
        actionToast.style.display = 'block';
        actionToast.style.animation = 'none';
        void actionToast.offsetWidth; // 触发 reflow 重置动画
        actionToast.style.animation = 'toastSlideIn 0.3s ease-out';
        clearTimeout(showToast._timer);
        showToast._timer = setTimeout(() => {
            actionToast.style.opacity = '0';
            actionToast.style.transition = 'opacity 0.3s ease-out';
            setTimeout(() => {
                actionToast.style.display = 'none';
                actionToast.style.opacity = '1';
                actionToast.style.transition = '';
            }, 300);
        }, 3000);
    }

    function escapeHtml(str) {
        const div = document.createElement('div');
        div.textContent = str || '';
        return div.innerHTML;
    }

    connectWS();

    document.addEventListener('click', function initAudio() {
        SFX.click(); 
        document.removeEventListener('click', initAudio);
    }, { once: true });

    // ===== AI 顾问面板逻辑 =====
    let aiPanelOpen = false;
    let aiAnalysisTimer = null;
    const aiPanel = document.getElementById('aiPanel');
    const aiAdvisorBtn = document.getElementById('aiAdvisorBtn');
    const aiPanelClose = document.getElementById('aiPanelClose');
    const aiStyleSelect = document.getElementById('aiStyleSelect');
    const aiWaiting = document.getElementById('aiWaiting');
    const aiContent = document.getElementById('aiContent');
    const aiLoading = document.getElementById('aiLoading');

    // 打开/关闭 AI 面板
    if (aiAdvisorBtn) {
        aiAdvisorBtn.addEventListener('click', () => {
            SFX.click();
            aiPanelOpen = !aiPanelOpen;
            aiPanel.style.display = aiPanelOpen ? 'flex' : 'none';
            if (aiPanelOpen && gameState && gameState.roundStarted && gameState.phase !== 5) {
                requestAIAnalysis();
            }
        });
    }
    if (aiPanelClose) {
        aiPanelClose.addEventListener('click', () => {
            SFX.click();
            aiPanelOpen = false;
            aiPanel.style.display = 'none';
        });
    }

    // 切换顾问风格 → 重新请求分析
    if (aiStyleSelect) {
        aiStyleSelect.addEventListener('change', () => {
            if (aiPanelOpen && gameState && gameState.roundStarted && gameState.phase !== 5) {
                requestAIAnalysis();
            }
        });
    }

    function requestAIAnalysis() {
        // 防抖：300ms 内只发一次请求
        clearTimeout(aiAnalysisTimer);
        aiAnalysisTimer = setTimeout(() => {
            const style = parseInt(aiStyleSelect.value) || 0;
            // 显示加载状态
            aiWaiting.style.display = 'none';
            aiContent.style.display = 'none';
            aiLoading.style.display = 'flex';
            send({ type: 'request_analysis', style: style });
        }, 300);
    }

    function handleAnalysisResult(msg) {
        aiLoading.style.display = 'none';

        if (msg.error) {
            aiWaiting.style.display = 'flex';
            aiContent.style.display = 'none';
            return;
        }

        const a = msg.analysis;
        if (!a) {
            aiWaiting.style.display = 'flex';
            aiContent.style.display = 'none';
            return;
        }

        aiWaiting.style.display = 'none';
        aiContent.style.display = 'block';

        // 手牌强度环
        const strengthPct = Math.round(a.handStrength * 100);
        const ringEl = document.getElementById('aiStrengthRing');
        const valueEl = document.getElementById('aiStrengthValue');
        if (ringEl && valueEl) {
            const circumference = 2 * Math.PI * 42; // ≈264
            const offset = circumference * (1 - a.handStrength);
            ringEl.style.strokeDashoffset = offset;
            // 根据强度渐变颜色
            if (a.handStrength >= 0.7) {
                ringEl.style.stroke = 'var(--success)';
            } else if (a.handStrength >= 0.45) {
                ringEl.style.stroke = 'var(--warning)';
            } else {
                ringEl.style.stroke = 'var(--accent)';
            }
            valueEl.textContent = strengthPct + '%';
        }

        // 胜率条
        const winPct = Math.round(a.winRate * 100);
        const tiePct = Math.round(a.tieRate * 100);
        const losePct = 100 - winPct - tiePct;
        document.getElementById('aiBarWin').style.width = winPct + '%';
        document.getElementById('aiBarTie').style.width = tiePct + '%';
        document.getElementById('aiBarLose').style.width = losePct + '%';
        document.getElementById('aiWinLabel').textContent = '胜 ' + winPct + '%';
        document.getElementById('aiTieLabel').textContent = '平 ' + tiePct + '%';
        document.getElementById('aiLoseLabel').textContent = '负 ' + losePct + '%';

        // 操作建议
        const adviceList = document.getElementById('aiAdviceList');
        adviceList.innerHTML = '';
        (a.advice || []).forEach(adv => {
            const tag = document.createElement('div');
            let cls = 'ai-advice-tag ';
            if (adv.action.includes('加注')) cls += 'raise';
            else if (adv.action.includes('跟注')) cls += 'call';
            else if (adv.action.includes('过牌')) cls += 'check';
            else if (adv.action.includes('弃牌')) cls += 'fold';
            tag.className = cls;
            tag.innerHTML = `<span class="advice-pct">${Math.round(adv.percentage)}%</span><span class="advice-name">${escapeHtml(adv.action)}</span>`;
            tag.title = adv.reason || '';
            adviceList.appendChild(tag);
        });

        // 建议摘要
        const summaryEl = document.getElementById('aiSummary');
        summaryEl.textContent = a.summary || '';
        // LLM 增强标记
        const existingBadge = summaryEl.querySelector('.ai-enhanced-badge');
        if (existingBadge) existingBadge.remove();
        if (a.aiEnhanced) {
            const badge = document.createElement('span');
            badge.className = 'ai-enhanced-badge';
            badge.textContent = '✨ AI增强';
            summaryEl.appendChild(badge);
        }

        // 对手范围
        const oppSection = document.getElementById('aiOpponentSection');
        const oppList = document.getElementById('aiOpponentList');
        if (a.opponentRanges && a.opponentRanges.length > 0) {
            oppSection.style.display = 'block';
            oppList.innerHTML = '';
            a.opponentRanges.forEach(opp => {
                const item = document.createElement('div');
                item.className = 'ai-opponent-item';
                let barClass = 'weak';
                if (opp.strength === '强牌') barClass = 'strong';
                else if (opp.strength === '中等牌') barClass = 'medium';
                item.innerHTML = `
                    <div class="ai-opponent-name">${escapeHtml(opp.playerName)}</div>
                    <div class="ai-opponent-range">${escapeHtml(opp.rangeDesc)} (${opp.strength})</div>
                    <div class="ai-opponent-bar"><div class="ai-opponent-bar-fill ${barClass}" style="width: ${Math.round(opp.rangeWidth * 100)}%"></div></div>
                `;
                oppList.appendChild(item);
            });
        } else {
            oppSection.style.display = 'none';
        }

        // 快速数据
        document.getElementById('aiPotOdds').textContent = a.potOdds > 0 ? a.potOdds.toFixed(1) + ':1' : '-';
        document.getElementById('aiReqEquity').textContent = a.requiredEquity > 0 ? Math.round(a.requiredEquity * 100) + '%' : '-';
        document.getElementById('aiPosition').textContent = a.position || '-';
    }

    // ===== 机器人管理弹窗逻辑 =====
    const botOverlay = document.getElementById('botOverlay');
    const botModalClose = document.getElementById('botModalClose');
    const botStyleCards = document.querySelectorAll('.bot-style-card');

    function showBotModal() {
        botOverlay.style.display = 'flex';
    }

    function hideBotModal() {
        botOverlay.style.display = 'none';
    }

    if (botModalClose) {
        botModalClose.addEventListener('click', () => {
            SFX.click();
            hideBotModal();
        });
    }

    if (botOverlay) {
        botOverlay.addEventListener('click', (e) => {
            if (e.target === botOverlay) hideBotModal();
        });
    }

    botStyleCards.forEach(card => {
        card.addEventListener('click', () => {
            SFX.click();
            const style = parseInt(card.dataset.style);
            send({ type: 'add_bot', style: style });
            hideBotModal();
        });
    });

})();
