# Padrão de desenvolvimento

Servidor de Ragnarok Online em Go (login + char + map num processo só), compatível com o rAthena.
Alvo: **Pré-Renewal**, cliente **2025-07-16 Ragexe** (cliente "main", não RagexeRE).
Este arquivo é o padrão que seguimos; o Claude Code lê ele sozinho em toda sessão.

## 1. O rAthena é a fonte da verdade

Antes de implementar qualquer coisa, leia como o rAthena faz e copie o comportamento:

- **Regras**: `src/map/*.cpp` (`pc.cpp`, `clif.cpp`, `battle.cpp`, `mob.cpp`, `status.cpp`, `skill.cpp`...).
- **Dados**: `db/*.yml` (mode `pre-re` + `db/import`), nunca tabelas copiadas à mão.
- **Configuração**: os valores padrão de `conf/battle/*.conf` viram constantes com o nome da opção no comentário
  (ex.: `basicSkillCheck = true // basic_skill_check`).
- **Pacotes**: formato em `src/map/packets_struct.hpp` / `packets.hpp` / comentários de `clif.cpp`. Atenção aos
  `#if PACKETVER_MAIN_NUM / PACKETVER_RE_NUM`: o nosso cliente é *main*, então vale o ramo `MAIN` (ou o `#else` de
  condições só `RE`/`ZERO`).
- Cite a função do rAthena no comentário do código Go (`// pc_skillup: ...`, `// clif_skillinfoblock, ZC_SKILLINFO_LIST (0x010f)`),
  para qualquer um conferir depois.

Quando simplificar ou deixar algo de fora, **diga no código** com um comentário `// shortcut: ...` explicando o
que o rAthena faz e nós não. Nada de divergência silenciosa.

## 2. Organização do código

- Tudo em `package main`, pasta `cmd/server`. Um arquivo por sistema: `skilldb.go` (carregar dados),
  `skill.go` (regras + pacotes), `mobai.go`, `regen.go`, `exp.go`, `flooritem.go`...
- **Carregadores** leem do diretório do rAthena (`-rathena` / `RATHENA_DIR`), seguindo `Footer.Imports` e `Mode`
  como o rAthena, e com entradas posteriores sobrescrevendo campos (`loadByID`, `loadJobFile`, `loadTreeFile`).
  Sem `-rathena` o servidor ainda sobe com um mínimo embutido (Aprendiz, alguns itens, skills do Aprendiz).
- **Construtores de pacote** são funções puras que devolvem `[]byte` little-endian (`skillListPacket`,
  `skillUpdate`, `parChange`...). Fáceis de testar byte a byte.
- **Pacotes do cliente**: todo pacote recebido entra em `mapPacketLen` (map.go) com o tamanho e o nome, e é
  tratado no `switch` de `dispatch`. Pacote que aparece como `unknown packet 0x....` no log: descubra o nome e o
  tamanho no rAthena e registre (mesmo que seja só para ignorar, com comentário dizendo isso).
- Comentários, nomes, mensagens de commit e PR em **inglês**; conversa com o usuário em português.

## 3. Concorrência

- `MapServer.mu` (`s.mu`) guarda sessões, posição/andar, visão, monstros, itens no chão, ataque e regen.
- `CharServer.mu` (`s.Char.mu`) guarda os campos de `Character`.
- **Ordem dos locks: `s.mu` → `Char.mu`**, nunca o contrário.
- Monte os pacotes com o lock, escreva no socket depois quando possível. `broadcast` pega `s.mu` sozinho;
  dentro de `s.mu` use `broadcastLocked`.
- Funções documentam o que esperam: `// Caller holds s.mu.` / `// Caller holds Char.mu.`
- `SaveChar` salva uma cópia (snapshot) feita sob lock: slices e maps novos do `Character` precisam ser copiados lá.

## 4. Banco de dados

- Usamos as **tabelas do rAthena** (`sql-files/main.sql`), para o rAthena e este servidor poderem dividir o banco.
- Nunca apague o que não entendemos: itens fora do `itemDB` ficam na tabela, colunas extras do inventário são
  preservadas, linhas de `skill` com `flag` ≠ 0 não são tocadas (`INSERT IGNORE`).
- Personagem apagado: apague também as tabelas filhas que já usamos (`inventory`, `skill`, ...).

## 5. Testes

- Todo sistema novo vem com teste: regras (fórmulas, níveis, pontos), construtores de pacote (tamanho, cabeçalho,
  campos nos offsets certos) e carregadores (YAML temporário com `writeFile` + `t.TempDir()`, cobrindo imports,
  override e casos de erro).
- `TestRathena*` carregam os dados reais quando `RATHENA_DIR` está definido e conferem que o embutido bate.
- `TestSQLStore` roda contra um MariaDB real quando `RAGNAROK_TEST_DB` tem um DSN.
- Mudou a sequência de pacotes do login/entrada no mapa? Atualize `TestMapEnter`.
- Antes de qualquer commit:

```powershell
gofmt -w ./cmd
go vet ./...
go test ./... -count=3
```

(`-count=3` pega teste que depende de ordem de map ou de tempo. Rode com `RATHENA_DIR` e `RAGNAROK_TEST_DB`
definidos para não pular os testes de integração.)

## 6. Fluxo de trabalho

1. **Uma funcionalidade por branch**: `feat/<nome>` (ex.: `feat/skill-tree`), `fix/<nome>`, `docs/<nome>`,
   criada a partir da `main` atualizada. A próxima funcionalidade vem do [ROADMAP.md](ROADMAP.md) (primeiro item
   não marcado), a não ser que o usuário peça outra; o mesmo PR marca o item e acrescenta o que ficou para depois.
2. **Estudar** o rAthena (regra, dados, pacotes, config) antes de escrever código.
3. **Implementar em passos pequenos**: a menor parte que já dá para testar no cliente
   (ex.: primeiro lista de skills + gastar pontos; usar skills fica para a próxima).
4. **Testes + gofmt + vet** passando.
5. **Reiniciar o servidor** e **testar no cliente** de verdade. Ler o log do servidor depois do teste:
   pacotes desconhecidos, erros, comportamento estranho.
6. Se precisar de algo para testar mais rápido, crie um **comando de teste** em `command.go`
   (`@warp`, `@item`, `@heal`, `@levelup`, `@exp`...) e coloque na ajuda (`commandHelp`).
7. **Commit** só depois que funcionou no cliente. Mensagem em inglês:
   - título curto no imperativo/descritivo;
   - corpo explicando o que foi feito e qual função/regra do rAthena foi seguida;
   - última linha `Not yet: ...` com o que ficou de fora.
8. **PR** para `main` com:
   - `## Summary`: o que mudou, em tópicos;
   - `Not yet: ...`;
   - `## Test plan`: checklist com `go test ./... -count=3`, testes novos e "Tested in the 2025-07-16 client".
9. Depois do merge: `git switch main`, `git pull --ff-only` e partir para a próxima funcionalidade.

Ao terminar cada parte, explique ao usuário em português: o que mudou, **como testar no jogo**, o que ainda
**não** foi feito e qual é a sugestão para a próxima parte.

## 7. Segurança

- **Nunca** coloque senhas, DSN com senha ou contas no repositório nem em logs/chat.
  Use variáveis de ambiente (`RAGNAROK_DB`, `RAGNAROK_TEST_DB`) montadas por um script local que lê a senha
  de um arquivo fora do repositório.
- Hoje todo jogador pode usar todos os comandos `@` (marcado como `shortcut`). Antes de abrir para outras pessoas:
  níveis de GM, reativar `ipban_dynamic_pass_failure_ban` e trocar a conta inter-servidor `s1/p1` do rAthena.

## 8. Como rodar

```powershell
$env:RATHENA_DIR = '<pasta do rathena>'
$env:RAGNAROK_DB = 'ragnarok:<senha>@tcp(127.0.0.1:3306)/ragnarok'   # opcional: sem ele tudo fica em memória
go run ./cmd/server
```

Sem `RAGNAROK_DB` existem as contas `test/test` e `test2/test2`. Logar com `usuario_M` / `usuario_F` cria uma
conta nova (masculina/feminina). Feche com Ctrl+C: ele salva os personagens online antes de sair.
