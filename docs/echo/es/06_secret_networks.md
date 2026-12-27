---
id: 06_secret_networks
lang: es
areas:
  - ES.VOQ.GENERAL
  - ES.VOQ.ANNOUNCE
subject: "Grupos secretos y redes aisladas (Network Key)"
pin: true
---
VOQ ofrece dos niveles de comunicación privada para equipos, amigos y familias: **Grupos secretos** dentro de una red y **Redes secretas aisladas**.

### 1. Grupos secretos (`🔒 Grupos secretos`)
Ideales para chat privado y sala de voz cifrada dentro de la red actual.
- Protegidos con `MasterSecret` de 256 bits y `AES-256-GCM`.
- Usan temas ciegos por época: desde fuera es imposible saber quién pertenece al grupo.
- Rotación automática de clave (**Rekey**) al salir o expulsar a un miembro: los exmiembros no pueden leer nuevos mensajes.
- Incluyen **🎙️ Sala de voz** cifrada integrada.

### 2. Redes aisladas (`Network Key`)
¿Necesitas un «BBS de bolsillo» totalmente independiente? Crea tu propia red secreta.
- Genera una clave secreta larga (`Network Key` de 64 caracteres hex o frase fuerte).
- Todo el tráfico de ecos, listas y mensajes dentro de la red se cifra con la clave de red y es **completamente invisible** para `VOQ.BBS` y el Nostr público.
- Puedes crear tus propios ecos, reglas y círculo de confianza.

### Cómo lanzar tu red de forma segura
1. Abre el selector de redes en la barra superior → **Ecosistemas y redes secretas**.
2. Genera una clave aleatoria (evita contraseñas de diccionario como `team123`).
3. Comparte la invitación solo por un canal seguro (`NETMAIL` cifrado o en persona por código QR).
4. Nunca publiques tu `Network Key` en ecos públicos ni en otros mensajeros.

**Consejo:** para máxima separación, crea un perfil dedicado a tu red privada y evita escribir por error en un eco público.

---
📥 **Descargar e instalar VOQ:** https://v33r1e.github.io/voq
