# Blue Village Residence - Controle de Acesso

Cadastro e controle de acesso de moradores e veículos. O sistema roda como serviço do Windows,
abre em janela própria no servidor e nos computadores clientes (ou pelo navegador) e guarda os dados em um banco PostgreSQL.

Versão atual: **1.28.1**

> **Situação (29/12/2026):** no Windows, foram testados e funcionaram a instalação como Servidor e como
> Computador Cliente, a comunicação pela rede local, o backup agendado e o menu Logs. Ainda falta validar as faciais e antenas do
> condomínio (os testes automáticos usam aparelhos simulados). Siga o [roteiro de testes](#roteiro-de-testes)
> e use em paralelo com o controle atual antes de depender dele.

## Funcionalidades

- **Entrada:** usuário e senha individuais. Os campos não sugerem o que já foi digitado. A sessão **não expira**
  em nenhuma tela. Ela termina ao clicar em **Sair**, ao fechar a janela (o navegador pode mantê-la), ao
  reiniciar o servidor, ao restaurar um backup ou quando o usuário é desativado ou tem a senha trocada por
  outra pessoa. Clique em **Sair** ao deixar o computador ou na troca de turno.
- **Portaria:** moradores e veículos ativos, leituras e negados do dia, [vagas e mapa de vagas](#portaria), tags lidas sem cadastro e as 20 últimas leituras das antenas, com a
  [foto do morador](#portaria) e rolagem automática.
- **Moradores:** cadastro com bloco, apartamento, foto facial (webcam ou arquivo), consentimento LGPD e bloqueio por local.
- **Veículos:** carro ou moto, com placa, modelo, cor e tag, vinculados a um morador.
- **Histórico de acessos:** leituras das antenas, com filtro por data (até 500 registros).
- **Funcionários:** usuários do sistema, com reconhecimento facial, locais liberados e [perfis de acesso](#perfis).
- **Equipamentos** (só administrador): leitores faciais, antenas, endereços de rede e integração.
- **Backup** (só administrador): baixar, restaurar e agendar um backup diário.
- **Logs** (só administrador): entradas, saídas e tentativas sem sucesso, cadastros, alterações, exclusões,
  senhas, equipamentos e backups, com consulta por dia. Fechar a janela sem clicar em **Sair** não registra
  saída. Restaurar um backup não apaga os registros.

## Funciona sem internet

O sistema funciona **só com a rede local**: telas, banco de dados, faciais, antenas e backup não dependem
da internet. Ela só é usada para baixar o que for instalar (PostgreSQL, o sistema e, se faltar, o WebView2).
Mantenha a data e a hora dos computadores e aparelhos corretas.

## Requisitos

| | Servidor | Computador Cliente |
|---|---|---|
| Windows 64 bits | sim | sim |
| PostgreSQL 14 ou superior | sim | não |
| Microsoft Edge WebView2 Runtime | sim | sim |

- O **WebView2** já vem no Windows 11. A maioria dos Windows 10 também o tem; se faltar (ou no Windows
  Server), baixe no site da Microsoft o **Evergreen Bootstrapper**, ou o **Evergreen Standalone Installer**
  para computador sem internet.
- Servidor, clientes, faciais e antenas na mesma rede interna. Use IP fixo no servidor e nos aparelhos.

## Instalação

### Servidor

1. Instale o PostgreSQL (https://www.postgresql.org/download/windows/) e anote a senha do usuário `postgres`.
2. Execute `BlueVillage-Setup.exe` como administrador e escolha **Servidor**.
3. No próprio servidor, abra o atalho **Blue Village - Controle de acesso** e
   informe os dados do PostgreSQL. O banco é criado automaticamente.
4. Entre com o usuário `admin` e a **senha inicial**, informada pelo responsável pelo sistema (ela não é
   publicada aqui), e **troque a senha** no primeiro acesso.

A senha inicial só é aceita no próprio servidor. Pela rede, o acesso com ela é recusado. Um aviso fica na tela
enquanto o `admin` não a trocar.

Para atender computadores clientes, defina um IP fixo e deixe a rede do Windows como **Privada** ou
**Domínio** (em rede Pública o firewall bloqueia o acesso).

### Computador Cliente

Só é necessário se houver um computador separado do servidor. Ele não precisa de PostgreSQL.

1. Confira se o WebView2 está instalado (ver [Requisitos](#requisitos)).
2. Execute o mesmo `BlueVillage-Setup.exe` e escolha **Computador Cliente**.
3. Abra o sistema e informe o IP do servidor.
4. Compare o código mostrado com o do servidor (menu **Equipamentos**), confirme e responda **Sim** ao
   Windows para instalar o certificado.

Não é preciso baixar o certificado manualmente. Para mudar o IP depois: menu Iniciar > Blue Village >
**Configurar servidor**. O endereço também é pedido quando o servidor não responde.

### Atualização

1. Baixe um backup no menu **Backup**.
2. Execute o instalador novo por cima da versão atual, no servidor e depois nos clientes. O tipo de
   computador já vem marcado.

O banco de dados, a configuração e o certificado são mantidos. Ao atualizar de uma versão anterior à 1.21.0,
porteiro e supervisor passam a ter as permissões iniciais da tabela em [Perfis](#perfis).

Ao atualizar de uma versão anterior à 1.28.0, confira o **bloco e o apartamento** dos moradores já cadastrados
(ver [mapa de vagas](#portaria)) e o **sentido** (entrada ou saída) de cada antena.

### Desinstalação

Use "Aplicativos instalados" do Windows. O banco de dados, a configuração e os arquivos em
`C:\ProgramData\BlueVillage` são preservados.

## Uso em rede

- **Um computador só:** instale como Servidor. O endereço http://localhost:8080 também funciona no navegador.
- **Servidor e cliente:** o cliente fala apenas com o servidor; só o servidor acessa o banco de dados.
- Fechar a janela não para o sistema: o serviço continua atendendo as antenas e os leitores. O servidor
  precisa ficar ligado para os clientes funcionarem.
- Acesse pelo IP ou pelo nome do computador servidor. Outros nomes são recusados.

### Certificado e código de conferência

O certificado protege senhas e dados na rede. Cada servidor gera o seu na primeira execução, e o
**código de conferência** o identifica.

- Atualizar ou reinstalar no mesmo computador mantém o código.
- Um **servidor novo gera outro código**. Nos clientes, conecte novamente e confira o código novo.
- Trocar o **nome** do computador servidor também gera um novo. Trocar o IP não.
- A instalação no cliente é feita uma vez para cada usuário do Windows.

**Pelo navegador** (opcional, sem o aplicativo): baixe o certificado em
`http://IP-DO-SERVIDOR:8080/certificado`, instale em **Autoridades de Certificação Raiz Confiáveis**
e acesse `https://IP-DO-SERVIDOR:8443`.

### Migração para um servidor novo

1. No servidor atual, baixe um backup.
2. Instale o PostgreSQL e o sistema no servidor novo e restaure o backup.
3. Digite novamente as senhas em cada equipamento.
4. No computador antigo, execute o instalador e escolha **Computador Cliente** (ou desinstale), para não
   haver dois servidores ativos.
5. Em cada cliente, use **Configurar servidor**, informe o IP novo e confira o código novo.

## Portaria

- **Vínculo com a vaga:** tag → veículo → morador → bloco e apartamento. O bloco (escolhido em uma lista) e o
  apartamento ficam no cadastro do **morador**; se ele mudar de unidade, os veículos vão junto. Moradores do
  mesmo apartamento dividem a mesma vaga.
- **Quadros:** total de vagas, disponíveis e ocupadas. A contagem depende de uma antena de entrada e uma de
  saída; sem as duas, o administrador vê um aviso.
- **Mapa de vagas:** o botão **Mapa de vagas** mostra os blocos **Itacaré, Jurerê e Gunga**, com os
  apartamentos 01 a 08 (térreo) e 101 a 708. Carro **verde**: vaga disponível; **vermelho**: ocupada. É uma
  organização por bloco e andar, não a posição física na garagem. Só aparece para perfis que consultam
  moradores. Mostra quem está fora de casa: não deixe a tela à vista de visitantes.
  - Cadastros com bloco ou apartamento fora desse padrão ficam fora do mapa e dos quadros, com aviso.
- **Vagas:** o condomínio tem **192 vagas**, uma por unidade. A vaga fica ocupada enquanto algum veículo da
  unidade está dentro. A leitura liberada na antena de **saída** libera a vaga e, na de **entrada**, ocupa.
  - Em **Equipamentos**, informe em cada antena se ela é de entrada ou de saída.
  - Veículo cadastrado e ainda não lido conta como dentro. Unidade sem veículo conta como vaga disponível.
  - No cadastro do veículo, informe **Carro** ou **Moto**. A moto divide a vaga do apartamento: a vaga
    continua ocupada enquanto ela estiver dentro, mesmo que o carro saia. As vagas de moto do condomínio não
    são contadas.
  - Veículo ou morador desativado não conta. Se a antena deixar de ler um carro, a contagem se corrige na
    passagem seguinte.
- A lista **Últimas leituras das antenas** rola sozinha: desce devagar, volta ao topo e pula para o topo
  quando chega uma leitura nova. Pare o mouse sobre ela para a rolagem parar.
- A foto é a do cadastro do **morador dono do veículo**, mesmo que outra pessoa esteja dirigindo.
  Aparece "sem foto" quando a tag não tem cadastro, o morador não tem foto ou o perfil não consulta moradores.
- Leituras feitas antes da versão 1.25.0 não mostram foto.
- A foto é um dado pessoal sensível (LGPD): posicione a tela para que visitantes não a vejam.

## Perfis

Cada usuário vê CPF, telefone e foto apenas dos funcionários que o seu perfil pode cadastrar (e os próprios).

Em **Funcionários → Perfis de acesso**, o administrador escolhe o que cada perfil pode fazer e pode criar
perfis novos. A instalação começa assim:

| Ação | Porteiro | Supervisor | Administrador |
|---|:---:|:---:|:---:|
| Portaria (com as últimas leituras) | sim | sim | sim |
| Consultar moradores e veículos | sim | sim | sim |
| Cadastrar e editar moradores e veículos | não | sim | sim |
| Ver histórico de acessos | não | não | sim |
| Cadastrar e editar funcionários | não | sim (só porteiros) | sim |

Sempre exclusivos do Administrador: **excluir** qualquer cadastro, gerenciar perfis, equipamentos, backup
e logs. Quem não é administrador só cadastra funcionários em um perfil com menos permissões que o seu.
Por isso, se o Porteiro receber uma permissão que o Supervisor não tem, o Supervisor deixa de cadastrar
porteiros.

- Excluir um perfil só é possível se nenhum funcionário o usar. Os três perfis padrão não são excluídos
  nem mudam de nome.
- Um perfil que cadastra veículos, mas não consulta moradores, vê apenas nome, bloco e apartamento deles.
- O usuário `admin` não pode ser excluído nem renomeado, e ninguém exclui o próprio usuário.

## Equipamentos

### Leitores faciais

| Equipamento | Integração |
|---|---|
| Hikvision (ex.: DS-K1T672MWF) | envio automático (ISAPI, biblioteca de faces 1, porta 1) |
| Intelbras (linha Bio-T) | envio automático (API CGI) |
| Control iD | envio automático (Access API, grupo de acesso 1) |
| Outros | exportação de fotos e planilha CSV (moradores e funcionários), ou novo driver em `facial.go` |

Cadastre cada leitor com nome, IP, usuário e senha do aparelho, use **Testar** e depois
**Sincronizar moradores**. As passagens registradas pelos leitores faciais ainda **não** são
importadas para o histórico.

### Antenas de tag veicular

- **Control iD iDUHF / iDUHF Lite** (a antena abre o portão sozinha): cadastre com IP, usuário e senha.
  O sistema grava os veículos liberados, tira o acesso dos desativados e importa as leituras para o histórico.
- **Antena genérica TCP** que envia o número da tag em texto, uma por linha: cadastre como `IP:porta`.
  O sistema apenas registra a leitura; não aciona o portão.
- **Controladora ou outro software:** `POST /api/integracao/acesso` com o token mostrado em Equipamentos.
- **Antena ligada por Wiegand a uma controladora:** não há integração. É preciso desenvolvê-la para o modelo.

**Se a antena Control iD não reconhecer um carro:** aproxime o veículo, abra o cadastro dele e, no campo
"Leitura feita pela antena", escolha a leitura que apareceu. Ao trocar o número da tag, faça a leitura de novo.

Zeros à esquerda e separadores do número da tag são ignorados.

### Como o acesso é atualizado

- **Bloquear em um local:** no cadastro do morador, desmarque o leitor (ex.: Academia).
- **Bloquear tudo:** desmarque "Cadastro ativo". Vale para as faciais e para os veículos dele.
- **Funcionários:** o cadastro tem foto, consentimento (LGPD) e locais liberados, como o de morador.
  Desativar tira o acesso ao sistema e às portas.
- **Motivo:** ao desativar um morador, veículo ou funcionário é obrigatório informar o motivo. A lista mostra o motivo, a
  data e quem desativou.
- **O sistema não apaga pessoas nem tags dos aparelhos**, nem ao excluir o cadastro: tira só o acesso.
  Na Hikvision e na Intelbras a validade do cadastro passa para uma data passada (confira a data e a hora do
  aparelho); na Control iD o cadastro sai dos grupos e regras de acesso.
- Para eliminar de fato a foto ou a tag (por exemplo, a pedido do titular, pela LGPD), apague no próprio
  aparelho. O número do cadastro na facial começa em 900000000 (moradores) ou 700000000 (funcionários)
  e, na antena, em 800000000.
- Ao trocar o número da tag de um veículo, a antiga continua gravada na antena, sem acesso, no usuário
  **Tags sem acesso**. Se o número for cadastrado de novo, ela passa para o novo veículo.
- Enviar uma foto nova substitui a anterior no leitor; a pessoa não é apagada.
- **Aparelho sem comunicação:** a alteração fica pendente e é reenviada a cada minuto.
- **Aparelho desativado no sistema:** recebe só os bloqueios; o restante vai quando for reativado.
- **Exclusão:** só é concluída depois que o acesso é bloqueado nos aparelhos ativos e nos desativados em
  que a pessoa ou o veículo foi gravado. Se um aparelho foi retirado de vez, exclua-o em **Equipamentos**.
- **Leitor novo:** nasce liberado para todos. Faça os bloqueios antes de sincronizar.
- **Excluir um equipamento** não apaga o que está gravado nele. Desative os cadastros antes.

Pessoas e tags cadastradas diretamente no aparelho, fora do sistema, não são removidas por aqui.

## Backup

- **Manual:** em **Backup > Baixar backup agora**, escolhendo a pasta onde salvar.
- **Agendado (opcional):** em **Backup > Backup automático agendado**, o administrador informa o horário
  e uma pasta **do servidor** (no aplicativo do servidor abre a janela de pastas do Windows; pelo navegador
  ou em um cliente, uma lista das pastas do servidor). O backup é gravado todos os dias, mesmo sem ninguém logado, e são mantidos
  os 30 mais recentes (`auto-bluevillage-*.zip`). Se o servidor estiver desligado no horário, é feito
  quando ele voltar; se falhar, há nova tentativa a cada 10 minutos, e o erro aparece na mesma tela.
  Use um disco local, pendrive ou HD externo; unidades de rede mapeadas não são alcançadas pelo serviço.
- Guarde também cópias fora do servidor.
- O arquivo `.zip` inclui moradores com fotos, veículos, funcionários com fotos, perfis, equipamentos, bloqueios,
  histórico de acessos e logs.
- **Não inclui** a configuração do banco, a chave de criptografia nem o certificado.
- Antes de cada restauração o sistema guarda uma cópia do estado atual em
  `C:\ProgramData\BlueVillage\backups`.
- A restauração substitui os dados (os logs são somados) e pede que todos entrem novamente. Se aparecer um aviso sobre algum aparelho, bloqueie nele o
  cadastro indicado.
- O arquivo contém dados pessoais e biométricos: guarde em local de acesso restrito.

## Segurança

- Senhas de login guardadas como hash bcrypt (não é possível recuperá-las).
- Senhas do PostgreSQL e dos equipamentos criptografadas com AES-256-GCM. A chave (`secret.key`) é
  protegida pela DPAPI do Windows e vale só naquele computador.
- Na rede, a interface usa HTTPS (porta 8443).
- Bloqueio de 5 minutos após 10 tentativas de entrada sem sucesso no mesmo usuário, ou 30 no mesmo computador.
- A integração de equipamentos (`/api/integracao/`) também aceita HTTP.
- Use somente na rede interna. **Nunca exponha o sistema à internet.**
- Fotos faciais são dados sensíveis (LGPD): colete o consentimento e restrinja o acesso.

## Solução de problemas

Configuração, log (`sistema.log`) e cópias de segurança ficam em `C:\ProgramData\BlueVillage`.

| Problema | O que verificar |
|---|---|
| Aviso sobre o WebView2 | Instalar o WebView2 (ver [Requisitos](#requisitos)) e abrir o sistema de novo |
| A janela ou a página não abre | Serviço "Blue Village - Controle de Acesso" iniciado em `services.msc` |
| "Sem conexão com o banco de dados" | Serviço do PostgreSQL iniciado |
| Cliente não conecta | Servidor ligado, IP correto, rede Privada ou Domínio, portas 8080 e 8443. Em máquina virtual, placa em modo **Bridge** |
| Aviso de certificado no cliente | **Configurar servidor** e conectar novamente; conferir data e hora |
| Webcam não funciona | Permitir o uso da câmera; no navegador, acessar por `https://` |
| Falha em facial ou antena | **Testar** em Equipamentos; conferir IP, usuário e senha |

## Roteiro de testes

1. O atalho aparece e o sistema volta sozinho depois de reiniciar o computador.
2. **Testar** funciona em cada facial e antena.
3. Um morador com foto é reconhecido nas faciais liberadas.
4. Bloqueado na academia, ele não entra lá, mas entra nas demais.
5. A tag do carro abre o portão e a leitura aparece no histórico e na Portaria, com a foto do morador.
   Ao sair, a vaga do apartamento fica verde no mapa; ao voltar, vermelha. Com carro e moto na mesma unidade,
   ela só fica verde quando os dois saírem.
6. Depois de desativar o carro e a pessoa, ambos **não** têm mais acesso.
7. Bloqueie alguém com a facial desligada, religue e confirme que o bloqueio chegou.
8. No cliente: conexão, login, webcam e "Salvar como" funcionam.
9. Um backup é baixado e restaurado com os dados corretos.
10. Porteiro e supervisor veem somente o que o perfil permite, e nenhum dos dois exclui.
11. Com a internet desligada, mas a rede local ligada, tudo continua funcionando.

## Desenvolvimento

Go (versão indicada em `go.mod`), PostgreSQL e NSIS.

    BV_TEST_PG="localhost 5432 postgres SENHA" go test ./...
    ./build.sh      # gera dist/BlueVillage-Setup.exe

A variável `BV_DATA` troca a pasta de dados. O GitHub Actions testa e gera o instalador a cada envio
para `main` (aba Actions > Artifacts). Uma tag `v*` publica o instalador em Releases.
