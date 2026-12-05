# Roadmap

A ordem das próximas features e por quê. A ordem segue duas regras: **o que destrava o quê** (não dá para
ter skill de ataque sem combate) e **fechar o ciclo de jogar** (andar → lutar → evoluir → recuperar → trocar de
classe → equipar → interagir com NPCs → jogar em grupo).

## Como usar

- Pegue o **primeiro item não marcado** da fase atual, a não ser que o usuário peça outra coisa.
- Uma feature por branch e, de preferência, **uma sessão nova do Claude por feature**: o `CLAUDE.md` e este
  arquivo dão o contexto, sem precisar do histórico de conversas antigas.
- No **mesmo PR** da feature: marque o item como feito (`[x]` com o número do PR), e acrescente aqui o que ficou
  para depois (o mesmo `Not yet:` do PR), no lugar certo da ordem.
- Itens pequenos que aparecerem nos testes (pacote desconhecido no log, bug) vão para **Pendências pequenas**.

## Feito

- [x] Login, seleção/criação de personagem, entrada no mapa, chat e comandos `@` de teste
- [x] Banco de itens do rAthena, inventário, equipar, itens de cura (#2)
- [x] Map cache do rAthena, andar com A*, warps (#3)
- [x] Fórmulas de status pré-renewal e banco de classes (#4)
- [x] Banco de monstros, spawns, visão (#5) e passeio aleatório (#6)
- [x] Ataque básico em monstros (#7)
- [x] EXP, level up e drops (#8)
- [x] Monstros revidam e agressivos; morte e renascer (#9)
- [x] Regen natural de HP/SP; sentar e levantar (#10)
- [x] Árvore e lista de skills, gastar pontos, Habilidade Básica 3 para sentar, `@exp` (#11)
- [x] Padrão de desenvolvimento no `CLAUDE.md` (#12)
- [x] Usar skills (Primeiros Socorros, Golpe Fulminante), `@useskill`, troca de classe por `@job`, munição no
  slot de munição (#14)

## Fase 2 — Skills (atual)

1. [ ] **Resto do fluxo de skills**: delay para andar depois da skill (`default_walk_delay` +
   `AfterCastWalkDelay`), cooldowns, linha de visão (`skill_wall_check`), skills no chão
   (`CZ_USE_SKILL_TOGROUND2`), skills mágicas e "misc" (`battle_calc_magic_attack`, `battle_calc_misc_attack`).
2. [ ] **Troca de classe pelo NPC**: requisitos (Habilidade Básica 9, nível de classe 10) e o NPC (depende da
   Fase 4); na troca, desequipar o que a classe não pode usar (`pc_isequip`) e `pc_resetstate` quando o nível de
   base passa do máximo.
3. [ ] **Skills passivas** que mudam status ou regen: Perícia com Espada (`SM_SWORD`), Recuperar HP
   (`SM_RECOVERY`), Recuperar SP (`MG_SRECOVERY`), Fé, etc. Também resolve o `shortcut` de regen sem skills.
4. [ ] **Skills de primeira classe**, uma classe por PR: Espadachim (Provocar, Impacto Explosivo, Vigor),
   Mago (Lanças, Escudo Mágico), Arqueiro (Rajada de Flechas, precisa de flechas), Noviço (Curar, Bênção, Agilidade),
   Mercador, Gatuno. Várias precisam da Fase 3 (status changes).

## Fase 3 — Status, combate completo e itens

1. [ ] **Status changes** (efeitos com duração: Provocar, Bênção, Agilidade, veneno, atordoamento...), com ícone
   no cliente e fim por tempo. rAthena: `status_change_start`, `status_change_end`, `clif_status_change`.
2. [ ] **Combate completo**: gastar munição em ataques e skills (Justiceiro, Arqueiro) e checar se combina com a
   arma; críticos, elemento da arma/armadura, tamanho e raça (as tabelas já são carregadas
   em `battledb.go`), mão esquerda, flechas.
3. [ ] **Limite de peso** ao pegar/receber itens (`item.go` ainda não limita) e penalidades de 50%/90%.
4. [ ] **Motor de script mínimo para itens**: `bonus` de equipamentos e cartas, `percentheal`, refino. Destrava a
   maior parte dos itens que hoje são recusados.

## Fase 4 — NPCs e mundo

1. [ ] **NPCs com script**: mostrar NPCs, diálogo (`mes`, `next`, `menu`, `close`), começando pela Kafra
   (salvar ponto de retorno) e pelo NPC de troca de classe.
2. [ ] **Lojas** de NPC (comprar/vender).
3. [ ] **Armazém** (Kafra) com a tabela `storage` do rAthena.
4. [ ] Warps e spawns criados por script (hoje só as linhas `warp`/`monster` são lidas).

## Fase 5 — Social

1. [ ] Mensagem privada (whisper) e lista de quem está online.
2. [ ] **Grupo (party)**: criar, convidar, dividir EXP e itens (as `shortcut` de `exp.go` e `flooritem.go`).
3. [ ] Troca entre jogadores (trade).
4. [ ] Atacar/curar outros jogadores onde for permitido (hoje só monstros são alvo).
5. [ ] Clãs (guild), mais para frente.

## Fase 6 — Monstros avançados

1. [ ] Skills de monstros (`mob_skill_db`).
2. [ ] Monstros que pegam itens do chão, ajudam outros, invocam escravos; MVPs e drops de MVP.

## Fase 7 — Antes de abrir para outras pessoas

1. [ ] Níveis de GM nas contas e comandos `@` só para GM.
2. [ ] Limite de criação de contas, `ipban_dynamic_pass_failure_ban` reativado, trocar a conta inter-servidor
   `s1/p1`, `char_del_delay`.
3. [ ] Desempenho: enviar só para quem está no alcance de visão e fila de envio por jogador (`broadcastLocked`).

## Pendências pequenas

- [ ] **Barra de atalhos**: salvar e carregar os atalhos (pacote `0x0b21` aparece no log ao arrastar uma skill;
  tabela `hotkey` do rAthena).
- [ ] O cliente às vezes reenvia "mapa carregado" (`0x007d`) várias vezes por segundo sem trocar de mapa:
  investigar a causa.
- [ ] Reiniciar voltando para a seleção de personagem (`CZ_RESTART` tipo 1).
- [ ] Relogar no meio de uma caminhada nasce no destino, não onde estava.
- [ ] `@damage` ainda diz que não há morte (agora há): deixar matar ou ajustar o comentário.
